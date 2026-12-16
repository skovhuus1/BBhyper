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
	err = tx.QueryRow(ctx, `SELECT cluster_reboot_blocker($1,$2,$3,$4) IS NOT NULL OR EXISTS(
 SELECT 1 FROM cluster_rollouts r WHERE r.cluster_id=$1 AND r.organization_id=$2 AND r.state IN ('running','paused')
 AND (r.state<>'running' OR (r.steps->r.position_index)->>'operationId' IS DISTINCT FROM $4::uuid::text
 OR EXISTS(SELECT 1 FROM cluster_rollout_moves m WHERE m.rollout=r.id AND m.phase<>'confirmed')))`, cluster, org, host, operation).Scan(&blocked)
	if err != nil {
		return err
	}
	if blocked {
		return ErrConflict
	}
	_, err = tx.Exec(ctx, `UPDATE jobs SET cluster_reboot_pending=true
 WHERE id=$1 AND host_id=$2 AND organization_id=$3 AND kind='update.boot' AND NOT cluster_reboot_pending`, operation, host, org)
	return err
}
