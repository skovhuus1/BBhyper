package inventory

import (
	"context"
	"time"
	"virtualization-platform/compute-engine"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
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
	BlockedGuests []string `json:"blockedGuests,omitempty"`
	Guests        []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"guests,omitempty"`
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
 COALESCE(cluster_reboot_blocker(cluster_id,organization_id,id,NULL),''),COALESCE(cluster_id::text,''),
 (SELECT jsonb_agg(jsonb_build_object('id',v.external_id,'name',COALESCE(NULLIF(v.observed_state->>'name',''),v.external_id)) ORDER BY v.observed_state->>'name',v.external_id)
 FROM host_resources v WHERE v.host_id=h.id AND v.present AND v.kind='vm' AND v.observation_valid AND v.observed_state->>'status'='running'
 AND v.observed_at BETWEEN now()-interval '2 minutes' AND now()+interval '30 seconds'),
 ARRAY(SELECT (CASE WHEN v.kind='container' THEN 'LXC' ELSE 'VM' END)||' · '||
 COALESCE(NULLIF(v.observed_state->>'name',''),v.external_id)
 FROM host_resources v WHERE v.host_id=h.id AND `+jobs.BootGuestBlockerSQL+`
 AND NOT COALESCE((v.kind='vm' AND v.observation_valid AND v.observed_state->>'status'='running'
 AND v.observed_at BETWEEN now()-interval '2 minutes' AND now()+interval '30 seconds'),false)
 ORDER BY v.kind,v.external_id) FROM host_connections h
		WHERE organization_id=$1 AND boot_update IS NOT NULL AND boot_update_seen_at IS NOT NULL ORDER BY name,id`, organizationID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (HostBootUpdate, error) {
		var result HostBootUpdate
		err := row.Scan(&result.HostID, &result.Host, &result.Ready, &result.CanReboot, &result.ObservedAt, &result.Boot, &result.Cluster, &result.RestartBlocker, &result.ClusterID, &result.Guests, &result.BlockedGuests)
		return result, err
	})
}

func (s *Service) ControlRolloutMove(ctx context.Context, org, host string, input compute.RolloutMove) (compute.RolloutMove, error) {
	client, id, err := s.connectAgent(ctx, s.db, org, host)
	if err != nil {
		return compute.RolloutMove{}, err
	}
	defer client.Close()
	if input.Live && input.Phase == "release" {
		if id != input.Source {
			return compute.RolloutMove{}, agent.ErrProtocol
		}
		var peer string
		clusterID := input.VM.ClusterID
		if input.DestinationCluster != "" {
			clusterID = input.DestinationCluster
		}
		err := s.db.QueryRow(ctx, `SELECT id::text FROM host_connections WHERE organization_id=$1 AND cluster_id=$2 AND agent_id=$3`, org, clusterID, input.Target).Scan(&peer)
		if err != nil {
			return compute.RolloutMove{}, err
		}
		target, expected, err := s.connectAgent(ctx, s.db, org, peer)
		if err != nil {
			return compute.RolloutMove{}, err
		}
		defer target.Close()
		if expected != input.Target {
			return compute.RolloutMove{}, agent.ErrProtocol
		}
		stage := input
		stage.Phase = "standby"
		ready, err := target.ControlRolloutMove(ctx, expected, stage)
		if err != nil {
			return compute.RolloutMove{}, err
		}
		if !ready.Received {
			stream := input
			stream.Phase = "stream"
			if err = client.RelayRollout(ctx, target, stream); err != nil {
				return compute.RolloutMove{}, err
			}
		}
		receipt, err := client.ControlRolloutMove(ctx, id, input)
		if err != nil {
			return compute.RolloutMove{}, err
		}
		// Resume as soon as the quorum receipt arrives, without waiting for
		// the next scheduler tick. Activation is idempotent on a lost reply.
		stage.Phase = "activate"
		if _, err = target.ControlRolloutMove(ctx, expected, stage); err != nil {
			return compute.RolloutMove{}, err
		}
		return receipt, nil
	}
	return client.ControlRolloutMove(ctx, id, input)
}
