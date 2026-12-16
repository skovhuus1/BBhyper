package inventory

import (
	"context"
	"time"
	"virtualization-platform/compute-engine"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/update-engine"
)

func (s *Service) DeliverUpdate(ctx context.Context, organizationID, hostID string, delivery *update.Delivery) (update.StagedUpdate, error) {
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return update.StagedUpdate{}, err
	}
	defer client.Close()
	return client.DeliverUpdate(ctx, expectedID, delivery)
}

func (s *Service) PlanUpdate(ctx context.Context, organizationID, hostID, manifestID string, input agent.UpdatePlanRequest) (update.NodePreview, error) {
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return update.NodePreview{}, err
	}
	defer client.Close()
	return client.PlanUpdate(ctx, expectedID, manifestID, input)
}

func (s *Service) ControlBootUpdate(ctx context.Context, organizationID, hostID string, input update.BootNodeCommand) (update.BootNodeUpdate, error) {
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return update.BootNodeUpdate{}, err
	}
	defer client.Close()
	return client.ControlBootUpdate(ctx, expectedID, input)
}

func (s *Service) ControlHostRestart(ctx context.Context, organizationID, hostID string, input update.HostRestartCommand) (update.HostRestartReceipt, error) {
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return update.HostRestartReceipt{}, err
	}
	defer client.Close()
	return client.ControlHostRestart(ctx, expectedID, input)
}

type HostBootUpdate struct {
	ClusterID      string                     `json:"clusterId,omitempty"`
	Cluster        string                     `json:"cluster,omitempty"`
	RestartBlocker string                     `json:"restartBlocker,omitempty"`
	HostID         string                     `json:"hostId"`
	Host           string                     `json:"host"`
	Ready          bool                       `json:"ready"`
	CanReboot      bool                       `json:"canReboot"`
	ObservedAt     time.Time                  `json:"observedAt"`
	Boot           update.BootNodeObservation `json:"boot"`
}

func (s *Service) HostBootUpdates(ctx context.Context, organizationID string) ([]HostBootUpdate, error) {
	rows, err := s.db.Query(ctx, `SELECT id::text,name,status='reachable' AND capabilities @> '{"bootUpdates":true}'::jsonb
		AND boot_update_seen_at>now()-interval '2 minutes',capabilities @> '{"bootReboot":true}'::jsonb,boot_update_seen_at,boot_update,
 COALESCE((SELECT c.name FROM host_clusters c WHERE c.id=h.cluster_id AND c.organization_id=h.organization_id),''),
 COALESCE(cluster_reboot_blocker(cluster_id,organization_id,id,NULL),''),COALESCE(cluster_id::text,'') FROM host_connections h
		WHERE organization_id=$1 AND boot_update IS NOT NULL AND boot_update_seen_at IS NOT NULL ORDER BY name,id`, organizationID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (HostBootUpdate, error) {
		var result HostBootUpdate
		err := row.Scan(&result.HostID, &result.Host, &result.Ready, &result.CanReboot, &result.ObservedAt, &result.Boot, &result.Cluster, &result.RestartBlocker, &result.ClusterID)
		return result, err
	})
}

func (s *Service) ControlRolloutMove(ctx context.Context, org, host string, input compute.RolloutMove) (compute.RolloutMove, error) {
	client, id, err := s.connectAgent(ctx, s.db, org, host)
	if err != nil {
		return compute.RolloutMove{}, err
	}
	defer client.Close()
	return client.ControlRolloutMove(ctx, id, input)
}
