package inventory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/compute-engine"
)

var ErrEvacuationInventory = errors.New("the host's current workloads could not be verified")

type HostEvacuationPreview struct {
	Workloads  []EvacuationWorkload `json:"workloads"`
	Idle       int                  `json:"idle"`
	Unverified []string             `json:"unverified,omitempty"`
	Revision   string               `json:"revision"`
	Plan       []jobs.EvacuationVM  `json:"-"`
}

type EvacuationWorkload struct {
	ID           string                     `json:"id"`
	Name         string                     `json:"name"`
	Kind         string                     `json:"kind"`
	Status       string                     `json:"status"`
	Destinations []LiveMigrationDestination `json:"destinations,omitempty"`
	revision     string
}

// HostEvacuation reads the source agent's current workloads, then compares
// each movable VM with the regular migration view. The handoff still needs
// the same destination inspection and explicit approval as an individual move.
func (s *Service) HostEvacuation(ctx context.Context, organization, host string) (HostEvacuationPreview, error) {
	probe, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	snapshot, err := s.evacuationSnapshot(probe, organization, host)
	if err != nil {
		return HostEvacuationPreview{}, err
	}
	return s.previewHostEvacuation(probe, organization, host, snapshot)
}

func (s *Service) previewHostEvacuation(probe context.Context, organization, host string, snapshot agent.Snapshot) (HostEvacuationPreview, error) {
	preview, err := evaluateEvacuationWorkloads(probe, snapshot.Resources, func(work context.Context, vm agent.Resource) (LiveMigrationDestinationView, error) {
		observed, err := s.observeLiveMigrationDestinations(work, organization, host, vm.ExternalID, "")
		switch {
		case errors.Is(err, ErrNotFound):
			return LiveMigrationDestinationView{SourceIssue: "evacuation_observation_changed"}, nil
		case err != nil:
			return LiveMigrationDestinationView{}, err
		case observed.view.SourceIssue == "" && observed.definitionRevision != vm.ConfigurationRevision:
			return LiveMigrationDestinationView{SourceIssue: "evacuation_observation_changed"}, nil
		default:
			return observed.view, nil
		}
	})
	if err != nil {
		return HostEvacuationPreview{}, err
	}
	if !snapshot.Capabilities.QEMU.Available {
		preview.Unverified = append(preview.Unverified, "vm")
	}
	if !snapshot.Capabilities.LXC.Available {
		preview.Unverified = append(preview.Unverified, "container")
	}
	preview.bindPlan()
	return preview, nil
}

func (s *Service) evacuationSnapshot(ctx context.Context, organization, host string) (agent.Snapshot, error) {
	client, node, err := s.connectAgent(ctx, s.db, organization, host)
	var failure agent.VMError
	if errors.Is(err, ErrNotFound) || (errors.As(err, &failure) && failure.Code == "host_not_found") {
		return agent.Snapshot{}, ErrNotFound
	}
	if err != nil {
		return agent.Snapshot{}, errors.Join(ErrEvacuationInventory, err)
	}
	defer client.Close()
	snapshot, err := client.Inventory(ctx)
	if err != nil || snapshot.AgentID != node {
		return agent.Snapshot{}, errors.Join(ErrEvacuationInventory, err)
	}
	return snapshot, nil
}

func (preview *HostEvacuationPreview) bindPlan() {
	for _, workload := range preview.Workloads {
		if workload.Status != "evacuation_candidates" {
			continue
		}
		item := jobs.EvacuationVM{ID: workload.ID, Name: workload.Name, Revision: workload.revision}
		for _, target := range workload.Destinations {
			if target.Status == "cluster_confirmed" {
				item.Destinations = append(item.Destinations, target.ID)
			}
		}
		// Selected hosts are deterministic even if inventory scan order differs.
		slices.Sort(item.Destinations)
		preview.Plan = append(preview.Plan, item)
	}
	body, _ := json.Marshal(struct {
		Preview HostEvacuationPreview
		Plan    []jobs.EvacuationVM
	}{*preview, preview.Plan})
	sum := sha256.Sum256(body)
	preview.Revision = hex.EncodeToString(sum[:])
}

func (s *Service) InspectEvacuationDestination(ctx context.Context, organization, source, vm, target, operation string) (jobs.LiveMigrationRequest, string, error) {
	candidate, request, err := s.inspectLiveMigrationDestination(ctx, organization, source, vm, target, operation)
	if errors.Is(err, ErrNotFound) {
		return jobs.LiveMigrationRequest{}, "evacuation_observation_changed", nil
	}
	if err != nil {
		return jobs.LiveMigrationRequest{}, "", err
	}
	if candidate.Status != migrationChecksConfirmed {
		return jobs.LiveMigrationRequest{}, candidate.Status, nil
	}
	return request, "", nil
}

func (s *Service) RemainingEvacuationWorkloads(ctx context.Context, organization, host string) ([]jobs.EvacuationBlocker, error) {
	snapshot, err := s.evacuationSnapshot(ctx, organization, host)
	if err != nil {
		return nil, err
	}
	var blockers []jobs.EvacuationBlocker
	if !snapshot.Capabilities.QEMU.Available {
		blockers = append(blockers, jobs.EvacuationBlocker{Code: "evacuation_vm_inventory_unavailable"})
	}
	if !snapshot.Capabilities.LXC.Available {
		blockers = append(blockers, jobs.EvacuationBlocker{Code: "evacuation_container_inventory_unavailable"})
	}
	for _, resource := range snapshot.Resources {
		if resource.Kind != "vm" && resource.Kind != "container" {
			continue
		}
		status := evacuationWorkloadStatus(resource)
		if status == "idle" {
			continue
		}
		if status == "" {
			status = "evacuation_vm_active"
		}
		blockers = append(blockers, jobs.EvacuationBlocker{Name: resource.Name, Code: status})
	}
	return blockers, nil
}

func evaluateEvacuationWorkloads(ctx context.Context, resources []agent.Resource,
	destinations func(context.Context, agent.Resource) (LiveMigrationDestinationView, error),
) (HostEvacuationPreview, error) {
	preview := HostEvacuationPreview{Workloads: make([]EvacuationWorkload, 0)}
	var probe []agent.Resource
	for _, resource := range resources {
		if resource.Kind != "vm" && resource.Kind != "container" {
			continue
		}
		status := evacuationWorkloadStatus(resource)
		if status == "idle" {
			preview.Idle++
			continue
		}
		preview.Workloads = append(preview.Workloads, EvacuationWorkload{
			ID: resource.ExternalID, Name: resource.Name, Kind: resource.Kind, Status: status, revision: resource.ConfigurationRevision,
		})
		probe = append(probe, resource)
	}
	inspections, work := errgroup.WithContext(ctx)
	inspections.SetLimit(4)
	for index, vm := range probe {
		if preview.Workloads[index].Status != "" {
			continue
		}
		inspections.Go(func() error {
			view, err := destinations(work, vm)
			if err != nil {
				return err
			}
			item := &preview.Workloads[index]
			item.Status = view.SourceIssue
			if item.Status != "" {
				return nil
			}
			item.Destinations = view.Destinations
			for _, target := range view.Destinations {
				if target.Status == "cluster_confirmed" {
					item.Status = "evacuation_candidates"
					return nil
				}
			}
			item.Status = "evacuation_no_destination"
			return nil
		})
	}
	if err := inspections.Wait(); err != nil {
		return HostEvacuationPreview{}, err
	}
	slices.SortFunc(preview.Workloads, func(a, b EvacuationWorkload) int {
		if byName := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); byName != 0 {
			return byName
		}
		if byKind := strings.Compare(a.Kind, b.Kind); byKind != 0 {
			return byKind
		}
		return strings.Compare(a.ID, b.ID)
	})
	return preview, nil
}

func evacuationWorkloadStatus(vm agent.Resource) string {
	switch {
	case vm.Status == "stopped":
		return "idle"
	case vm.Kind == "container":
		return "evacuation_container_active"
	case vm.Paused || vm.Status == "suspended":
		return "evacuation_vm_paused"
	case vm.Status != "running":
		return "evacuation_vm_state_unconfirmed"
	case !compute.ValidMediaDigest(vm.ConfigurationRevision):
		return "vm_definition_unavailable"
	default:
		return ""
	}
}
