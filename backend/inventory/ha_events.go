package inventory

import (
	"context"
	"errors"
	"strconv"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/cluster-engine"
)

func recordHAFailoverPage(ctx context.Context, tx pgx.Tx, host, agentID string, page cluster.HAEventPage) error {
	var organization string
	var after cluster.HAEventCursor
	if err := tx.QueryRow(ctx, `SELECT organization_id::text,ha_event_cursor FROM host_connections
		WHERE id=$1 AND agent_id=$2 FOR UPDATE`, host, agentID).Scan(&organization, &after); err != nil {
		return err
	}
	if !page.Valid(agentID, cluster.HAEventCursor{}) {
		return agent.ErrProtocol
	}
	if page.Next.SameQuorum(after) && page.Next.Revision <= after.Revision {
		return nil
	}
	if !page.Valid(agentID, after) {
		return agent.ErrProtocol
	}
	for _, entry := range page.Entries {
		if err := recordHAFailover(ctx, tx, organization, host, entry.Event); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, "UPDATE host_connections SET ha_event_cursor=$2 WHERE id=$1", host, page.Next)
	return err
}

func recordHAFailover(ctx context.Context, tx pgx.Tx, organization, host string, event cluster.HAFailoverEvent) error {
	move := event.Handoff
	vm := move.Previous.VM
	var eventID string
	err := tx.QueryRow(ctx, `INSERT INTO ha_failover_events
		(organization_id,cluster_id,vm_id,handoff_id,generation,source_agent_id,destination_agent_id,automatic,confirmed_at)
		VALUES ($1,$2,$3,$4,$5::text::numeric,$6,$7,$8,$9)
		ON CONFLICT (organization_id,cluster_id,vm_id,handoff_id,generation) DO NOTHING RETURNING id::text`,
		organization, vm.ClusterID, vm.ID, move.ID, strconv.FormatUint(move.Previous.Generation+1, 10),
		move.Previous.Owner.NodeID, move.Destination.NodeID, move.HAAutomatic, event.ConfirmedAt).Scan(&eventID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT record_alert($1,$2,$3,'ha.failover.completed','info',
		COALESCE((SELECT observed_state->>'name' FROM host_resources WHERE host_id=$2 AND kind='vm' AND external_id=$4),$4::text)
		|| ' · ' || COALESCE((SELECT name FROM host_connections WHERE organization_id=$1 AND agent_id=$5),$5::uuid::text)
		|| ' → ' || (SELECT name FROM host_connections WHERE id=$2 AND organization_id=$1))`,
		organization, host, eventID, vm.ID, move.Previous.Owner.NodeID); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE alerts SET first_seen=$3,last_seen=$3
		WHERE organization_id=$1 AND subject_id=$2 AND kind='ha.failover.completed'`, organization, eventID, event.ConfirmedAt)
	return err
}
