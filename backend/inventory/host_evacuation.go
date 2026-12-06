package inventory

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
	"virtualization-platform/backend/agent"
	"virtualization-platform/compute-engine"
)

var ErrEvacuationInventory = errors.New("the host's current workloads could not be verified")

type HostEvacuationPreview struct {
	Workloads  []EvacuationWorkload `json:"workloads"`
	Idle       int                  `json:"idle"`
	Unverified []string             `json:"unverified,omitempty"`
}

type EvacuationWorkload struct {
	ID           string                     `json:"id"`
	Name         string                     `json:"name"`
	Kind         string                     `json:"kind"`
	Status       string                     `json:"status"`
	Destinations []LiveMigrationDestination `json:"destinations,omitempty"`
}

// HostEvacuation reads the source agent's current workloads, then compares
// each movable VM with the regular migration view. The handoff still needs
// the same destination inspection and explicit approval as an individual move.
func (s *Service) HostEvacuation(ctx context.Context, organization, host string) (HostEvacuationPreview, error) {
	probe, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	client, node, err := s.connectAgent(probe, s.db, organization, host)
	var failure agent.VMError
	if errors.Is(err, ErrNotFound) || (errors.As(err, &failure) && failure.Code == "host_not_found") {
		return HostEvacuationPreview{}, ErrNotFound
	}
	if err != nil {
		return HostEvacuationPreview{}, errors.Join(ErrEvacuationInventory, err)
	}
	snapshot, err := client.Inventory(probe)
	client.Close()
	if err != nil || snapshot.AgentID != node {
		return HostEvacuationPreview{}, errors.Join(ErrEvacuationInventory, err)
	}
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
	return preview, nil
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
			ID: resource.ExternalID, Name: resource.Name, Kind: resource.Kind, Status: status,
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
