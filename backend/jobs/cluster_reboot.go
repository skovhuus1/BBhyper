package jobs

import (
	"context"
	"github.com/jackc/pgx/v5"
)

// A pending reboot is a cluster-wide reservation, even while the target is
// still reporting "scheduled". Serialize admission before reading peers in
// a new READ COMMITTED statement, including retries and dispatch after a crash.
func checkClusterReboot(ctx context.Context, tx pgx.Tx, org, host, operation string) error {
	var cluster string
	err := tx.QueryRow(ctx, `SELECT c.id::text FROM host_connections h
 JOIN host_clusters c ON c.id=h.cluster_id AND c.organization_id=h.organization_id
 WHERE h.id=$1 AND h.organization_id=$2 FOR UPDATE OF c`, host, org).Scan(&cluster)
	if err == pgx.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	var blocked bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(
 SELECT 1 FROM host_connections h
 WHERE h.cluster_id=$1 AND h.organization_id=$2 AND (
 h.status<>'reachable' OR h.last_contact<now()-interval '2 minutes'
 OR h.last_contact>now()+interval '30 seconds'
 OR (h.id<>$3 AND (
 h.boot_update_seen_at IS NULL OR h.boot_update_seen_at<now()-interval '2 minutes'
 OR h.boot_update IS NULL
 OR COALESCE(h.boot_update->'update'->>'state','') IN ('rebooting','failed','reboot_failed','recovery_required')
 ))
 OR (h.id=$3 AND EXISTS(SELECT 1 FROM host_resources r WHERE r.host_id=h.id
 AND r.kind IN ('vm','container') AND r.present AND (NOT r.observation_valid OR
 r.observed_at<now()-interval '2 minutes' OR COALESCE(r.observed_state->>'status','')<>'stopped')))
 OR EXISTS(SELECT 1 FROM jobs j WHERE j.host_id=h.id AND j.organization_id=$2 AND j.kind='update.boot'
 AND j.request->>'action'='reboot' AND j.id<>$4 AND (
 j.status IN ('queued','running','retrying','recovery_required')
 OR (j.status='completed' AND j.result->>'state'='rebooting'
 AND (h.boot_update_seen_at IS NULL OR h.boot_update_seen_at<=j.finished_at
 OR (h.boot_update->'update'->>'planId'=j.request->>'planId'
 AND h.boot_update->'update'->>'state'='scheduled'
 AND h.boot_update->'update'->>'scheduledBoot'=j.result->>'scheduledBoot')))
 ))
 ))`, cluster, org, host, operation).Scan(&blocked)
	if err != nil {
		return err
	}
	if blocked {
		return ErrConflict
	}
	return nil
}
