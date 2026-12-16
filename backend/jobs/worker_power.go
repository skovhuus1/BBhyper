package jobs

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"os"
	"time"
	"virtualization-platform/cluster-engine"
)

// Serialize with admission. Keep the reservation until both the BMC and
// authenticated agent observations confirm that the node is back.
func (s *Service) reconcileWorker(ctx context.Context) error {
	dir := os.Getenv("BBHYPER_STANDBY_DIR")
	if dir == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 13*time.Second)
	defer cancel()
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var fleet, host, agent, state string
		err := tx.QueryRow(ctx, `SELECT w.cluster_id::text,w.host_id::text,w.agent_id::text,w.state
 FROM worker_power w JOIN host_clusters c ON w.cluster_id=c.id WHERE w.checked_at<now()-interval '25 seconds'
 ORDER BY w.checked_at LIMIT 1 FOR UPDATE OF w,c SKIP LOCKED`).Scan(&fleet, &host, &agent, &state)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var eligible, back bool
		err = tx.QueryRow(ctx, `SELECT coalesce(p.standby=h.id AND p.mode='automatic' AND p.consolidate AND h.capabilities->>'installationRole'='compute'
 AND p.checked_at>now()-interval '90 seconds' AND h.agent_id=$3 AND h.cluster_id=$1 AND
 (w.state IN ('sleeping','stopping') AND NOT coalesce(s.fresh,false) OR (s.empty AND s.fresh AND NOT s.alarm AND h.quorum_observation IN ('confirmed','unconfigured')))
 AND (SELECT count(*)>=2 AND bool_and(coalesce(q.fresh,false) AND NOT q.alarm AND peer.quorum_observation='confirmed')
 AND sum(q.capacity-q.used)>=p.reserve_mib FROM cluster_pressure q JOIN host_connections peer ON q.id=peer.id WHERE q.cluster_id=$1 AND q.id<>$2)
 AND NOT EXISTS(SELECT FROM cluster_rollouts WHERE cluster_id=$1 AND state IN ('running','paused'))
 AND NOT EXISTS(SELECT FROM jobs j JOIN host_connections n ON n.id=j.host_id WHERE n.cluster_id=$1 AND j.status IN ('queued','running','retrying','recovery_required'))
 AND NOT EXISTS(SELECT FROM peer_replication_plans WHERE enabled AND $2 IN (source_host_id,destination_host_id))
 AND NOT EXISTS(SELECT FROM backup_plans WHERE enabled AND host_id=$2)
 AND NOT EXISTS(SELECT FROM local_replication_plans WHERE enabled AND host_id=$2),false),
 coalesce(s.fresh AND h.agent_id=$3 AND h.last_contact>w.requested_at,false)
 FROM worker_power w JOIN host_connections h ON w.host_id=h.id LEFT JOIN cluster_pressure s ON s.id=h.id LEFT JOIN cluster_policy p ON p.cluster_id=w.cluster_id WHERE w.cluster_id=$1 AND w.host_id=$2`, fleet, host, agent).Scan(&eligible, &back)
		if err != nil {
			return err
		}
		wake := !eligible || state == "waking" || state == "uncertain"
		if wake {
			if _, err = tx.Exec(ctx, "UPDATE cluster_policy SET standby=NULL,next_move=now()+make_interval(secs=>cooldown_seconds) WHERE cluster_id=$1 AND standby=$2", fleet, host); err != nil {
				return err
			}
			if state == "requested" {
				_, err = tx.Exec(ctx, "DELETE FROM worker_power WHERE cluster_id=$1", fleet)
				return err
			}
		}
		// Persist that power may change before issuing an external request.
		if state == "requested" {
			_, err = tx.Exec(ctx, "UPDATE worker_power SET state='armed' WHERE cluster_id=$1", fleet)
			return err
		}
		confirmed, e := cluster.SetWorkerPower(ctx, dir, fleet, agent, wake)
		if e != nil {
			_, err = tx.Exec(ctx, "UPDATE worker_power SET checked_at=now(),state=CASE WHEN state='armed' THEN 'uncertain' ELSE state END WHERE cluster_id=$1", fleet)
			return err
		}
		if wake && confirmed && back {
			_, err = tx.Exec(ctx, "DELETE FROM worker_power WHERE cluster_id=$1", fleet)
			return err
		}
		next := "stopping"
		if wake {
			next = "waking"
		} else if confirmed {
			next = "sleeping"
		}
		_, err = tx.Exec(ctx, "UPDATE worker_power SET state=$2,checked_at=now() WHERE cluster_id=$1", fleet, next)
		return err
	})
}
