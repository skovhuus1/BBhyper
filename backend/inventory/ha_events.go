package inventory

import (
	"context"
	"errors"
	"strconv"
	"time"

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
	kind, severity := "ha.failover.completed", "info"
	var guestState *string
	var guestCheckedAt *time.Time
	if check := event.GuestCheck; check != nil {
		guestState, guestCheckedAt = &check.State, &check.CheckedAt
		switch check.State {
		case cluster.HAGuestResponsive:
			kind = "ha.failover.guest-responsive"
		case cluster.HAGuestTimedOut:
			kind, severity = "ha.failover.guest-timeout", "warning"
		case cluster.HAGuestInterrupted:
			kind, severity = "ha.failover.guest-interrupted", "warning"
		}
	}
	var eventID string
	err := tx.QueryRow(ctx, `INSERT INTO ha_failover_events
		(organization_id,cluster_id,vm_id,handoff_id,generation,source_agent_id,destination_agent_id,automatic,confirmed_at,guest_check,guest_checked_at)
		VALUES ($1,$2,$3,$4,$5::text::numeric,$6,$7,$8,$9,$10,$11)
		ON CONFLICT (organization_id,cluster_id,vm_id,handoff_id,generation) DO NOTHING RETURNING id::text`,
		organization, vm.ClusterID, vm.ID, move.ID, strconv.FormatUint(move.Previous.Generation+1, 10),
		move.Previous.Owner.NodeID, move.Destination.NodeID, move.HAAutomatic, event.ConfirmedAt, guestState, guestCheckedAt).Scan(&eventID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT record_alert($1,$2,$3,$6,$7,
		COALESCE((SELECT observed_state->>'name' FROM host_resources WHERE host_id=$2 AND kind='vm' AND external_id=$4),$4::text)
		|| ' · ' || COALESCE((SELECT name FROM host_connections WHERE organization_id=$1 AND agent_id=$5),$5::uuid::text)
		|| ' → ' || (SELECT name FROM host_connections WHERE id=$2 AND organization_id=$1))`,
		organization, host, eventID, vm.ID, move.Previous.Owner.NodeID, kind, severity); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE alerts SET first_seen=$3::timestamptz,last_seen=COALESCE($4::timestamptz,$3::timestamptz)
		WHERE organization_id=$1 AND subject_id=$2 AND kind=$5`, organization, eventID, event.ConfirmedAt, guestCheckedAt, kind)
	return err
}
