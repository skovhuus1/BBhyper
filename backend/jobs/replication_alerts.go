package jobs

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

// Reuse the same destination and source matching as the plan views. A scheduled,
// interrupted or failed transfer must never advance the last confirmed point.
const localDelayQuery = `WITH plans AS (
 SELECT p.id,p.organization_id,p.host_id,p.vm_id,latest.snapshot_at AS captured,p.monitoring_since,
 p.rpo_minutes * interval '1 minute' AS target,'replication.local-delayed' AS kind
 ` + localReplicationPlanFrom + `
 WHERE p.enabled FOR UPDATE OF p SKIP LOCKED
)` + observePlanDelay

const peerDelayQuery = `WITH plans AS (
 SELECT p.id,p.organization_id,p.source_host_id AS host_id,p.vm_id,
 (latest.result#>>'{receipt,capturedAt}')::timestamptz AS captured,p.monitoring_since,
 COALESCE(p.recovery_rpo_seconds*interval '1 second',p.rpo_minutes*interval '1 minute') AS target,
 'replication.peer-delayed' AS kind
 ` + peerReplicationPlanFrom + `
 WHERE p.enabled FOR UPDATE OF p SKIP LOCKED
)` + observePlanDelay

const observePlanDelay = `
 SELECT apply_alert_observation(p.organization_id,p.host_id,p.id,p.kind,'warning',
 h.name||' · '||COALESCE(NULLIF(vm.observed_state->>'name',''),p.vm_id::text),
 CASE WHEN p.captured>now() THEN NULL
 ELSE now()>COALESCE(p.captured,p.monitoring_since)+p.target END)
 FROM plans p JOIN host_connections h ON h.id=p.host_id AND h.organization_id=p.organization_id
 LEFT JOIN host_resources vm ON vm.host_id=p.host_id AND vm.kind='vm' AND vm.external_id=p.vm_id::text`

func (s *Service) observeReplicationDelays(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// Multiple management processes may run concurrently.
		var elected bool
		if err := tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock(790475363795421733)").Scan(&elected); err != nil || !elected {
			return err
		}
		for _, query := range []string{localDelayQuery, peerDelayQuery} {
			if _, err := tx.Exec(ctx, query); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Service) RunReplicationAlerts(ctx context.Context, log *slog.Logger) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for ctx.Err() == nil {
		work, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := s.observeReplicationDelays(work)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Error("observe replication delays", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
