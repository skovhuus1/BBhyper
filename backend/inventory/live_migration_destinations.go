package inventory

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
)

type LiveMigrationDestination struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

type LiveMigrationDestinationView struct {
	SourceIssue  string                     `json:"sourceIssue,omitempty"`
	Destinations []LiveMigrationDestination `json:"destinations"`
}

func (s *Service) LiveMigrationDestinations(ctx context.Context, organizationID, sourceID, vmID string) (LiveMigrationDestinationView, error) {
	view := LiveMigrationDestinationView{Destinations: []LiveMigrationDestination{}}
	var sourceAgent string
	var pending []string
	var pendingRows []int
	err := pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var vm agent.Resource
		var reachable, observed bool
		err := tx.QueryRow(ctx, `SELECT host.agent_id::text,host.status='reachable',resource.observation_valid,resource.observed_state
			FROM host_connections host JOIN host_resources resource ON resource.host_id=host.id
			WHERE host.organization_id=$1 AND host.id=$2 AND resource.external_id=$3 AND resource.kind='vm' AND resource.present`,
			organizationID, sourceID, vmID).Scan(&sourceAgent, &reachable, &observed, &vm)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		switch {
		case !reachable || !observed || vm.ExternalID != vmID:
			view.SourceIssue = "source_unreachable"
		case vm.Status != "running" || vm.Paused:
			view.SourceIssue = "vm_not_running"
		case !compute.ValidMediaDigest(vm.ConfigurationRevision):
			view.SourceIssue = "vm_definition_unavailable"
		case s.liveMigrationQuorum == nil:
			view.SourceIssue = "quorum_unconfigured"
		}
		if view.SourceIssue != "" {
			return nil
		}
		rows, err := tx.Query(ctx, `SELECT id::text,name,agent_id::text,status='reachable',capabilities
			FROM host_connections WHERE organization_id=$1 AND id<>$2 ORDER BY lower(name),name,id`, organizationID, sourceID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var candidate LiveMigrationDestination
			var identity string
			var reachable bool
			var capabilities agent.Capabilities
			if err := rows.Scan(&candidate.ID, &candidate.Name, &identity, &reachable, &capabilities); err != nil {
				return err
			}
			switch {
			case !reachable:
				candidate.Status = "host_unreachable"
			case !capabilities.VMCreate || !capabilities.KVMDevice || !capabilities.QEMU.Available:
				candidate.Status = "compute_unavailable"
			default:
				candidate.Status = "host_boot_unconfirmed"
				pending = append(pending, identity)
				pendingRows = append(pendingRows, len(view.Destinations))
			}
			view.Destinations = append(view.Destinations, candidate)
		}
		return rows.Err()
	})
	if err != nil || view.SourceIssue != "" {
		return view, err
	}

	quorum := s.liveMigrationQuorum
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	authority, closeQuorum, err := cluster.OpenLiveMigrationAuthority(probe, quorum.scope, quorum.connection)
	if err != nil {
		view.SourceIssue = "quorum_unavailable"
		return view, nil
	}
	defer closeQuorum()
	hosts, err := authority.ObserveLiveMigrationHosts(probe, vmID, sourceAgent, pending)
	switch {
	case errors.Is(err, cluster.ErrOwnershipMissing):
		view.SourceIssue = "vm_ownership_unregistered"
	case errors.Is(err, cluster.ErrOwnershipConflict):
		view.SourceIssue = "vm_owner_changed"
	case errors.Is(err, cluster.ErrOwnershipInHandoff):
		view.SourceIssue = "vm_handoff_pending"
	case errors.Is(err, cluster.ErrLiveMigrationSourceBootUnconfirmed):
		view.SourceIssue = "source_boot_unconfirmed"
	case err != nil:
		view.SourceIssue = "quorum_unavailable"
	default:
		for i, identity := range pending {
			if _, confirmed := hosts.Destinations[identity]; confirmed {
				view.Destinations[pendingRows[i]].Status = "cluster_confirmed"
			}
		}
	}
	return view, nil
}
