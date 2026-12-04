package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

const maxAttempts = 5
const clearedIncident = "a.kind <> 'ha.failover.completed' AND (a.resolved_at IS NOT NULL OR a.acknowledged_at IS NOT NULL)"

type delivery struct {
	id, organization, channel, kind, lease string
	attempt                                int
	settings                               []byte
	event                                  event
}

func (s *Service) Run(ctx context.Context, log *slog.Logger) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		job, err := s.claim(ctx)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			if ctx.Err() == nil {
				log.Error("could not claim notification delivery", "error", err)
			}
		default:
			if err := s.deliver(ctx, job); err != nil && ctx.Err() == nil {
				log.Error("could not record notification delivery", "delivery", job.id, "error", err)
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Service) claim(ctx context.Context) (delivery, error) {
	// Reconcile abandoned leases and suppressed incidents in small, non-blocking batches.
	_, err := s.db.Exec(ctx, `WITH obsolete AS (
		SELECT d.id,(c.disabled_at IS NOT NULL OR (`+clearedIncident+`)) AS skip
		FROM notification_deliveries d JOIN notification_channels c ON c.id=d.channel_id JOIN alerts a ON a.id=d.alert_id
		WHERE (d.status IN ('queued','retrying') OR (d.status='running' AND d.lease_until<=now()))
		AND (c.disabled_at IS NOT NULL OR (`+clearedIncident+`) OR d.attempts>=$1)
		ORDER BY d.available_at,d.id LIMIT 100 FOR UPDATE OF d SKIP LOCKED
	)
	UPDATE notification_deliveries d SET status=CASE WHEN o.skip THEN 'skipped' ELSE 'failed' END,
		finished_at=now(),lease_id=NULL,lease_until=NULL FROM obsolete o WHERE d.id=o.id`, maxAttempts)
	if err != nil {
		return delivery{}, err
	}
	var d delivery
	err = s.db.QueryRow(ctx, `WITH candidate AS (
		SELECT d.id,c.kind,c.settings,a.id AS event_id,a.kind AS event_kind,a.severity,a.source_name,a.host_id,a.subject_id,a.first_seen
		FROM notification_deliveries d JOIN notification_channels c ON c.id=d.channel_id JOIN alerts a ON a.id=d.alert_id
		WHERE d.attempts<$1 AND d.available_at<=now() AND
			(d.status IN ('queued','retrying') OR (d.status='running' AND d.lease_until<=now()))
			AND c.disabled_at IS NULL AND NOT (`+clearedIncident+`)
			AND NOT EXISTS (SELECT 1 FROM notification_maintenance m WHERE `+activeMaintenance+`)
			AND NOT EXISTS (
				SELECT 1 FROM alerts earlier JOIN notification_deliveries p ON p.alert_id=earlier.id AND p.channel_id=d.channel_id
				WHERE earlier.organization_id=a.organization_id AND earlier.kind=a.kind AND earlier.subject_id=a.subject_id
				AND earlier.id<>a.id AND p.attempted_at>now()-interval '15 minutes'
			)
		ORDER BY d.available_at,d.id LIMIT 1 FOR UPDATE OF d SKIP LOCKED
	)
	UPDATE notification_deliveries d SET status='running',attempts=d.attempts+1,attempted_at=now(),
		lease_id=gen_random_uuid(),lease_until=now()+interval '45 seconds'
	FROM candidate q WHERE q.id=d.id RETURNING d.id::text,d.organization_id::text,d.channel_id::text,q.kind,
		d.lease_id::text,d.attempts,q.settings,q.event_id::text,q.event_kind,q.severity,q.source_name,
		COALESCE(q.host_id::text,''),q.subject_id::text,q.first_seen`, maxAttempts).Scan(&d.id, &d.organization, &d.channel, &d.kind, &d.lease, &d.attempt,
		&d.settings, &d.event.ID, &d.event.Kind, &d.event.Severity, &d.event.Source, &d.event.HostID, &d.event.SubjectID, &d.event.FirstSeen)
	return d, err
}

func (s *Service) deliver(ctx context.Context, d delivery) error {
	result := outcome{}
	payload, err := s.vault.Open(vaultKey(d.organization, d.channel), d.settings)
	if err == nil {
		var channel ChannelInput
		if err := json.Unmarshal(payload, &channel); err == nil && channel.Kind == d.kind {
			timeout, cancel := context.WithTimeout(ctx, 18*time.Second)
			result = s.transport.send(timeout, channel, d.id, d.event)
			cancel()
		}
		clear(payload)
	}
	status := "failed"
	delay := time.Duration(0)
	if result.delivered {
		status = "delivered"
	} else if result.retry && d.attempt < maxAttempts {
		status = "retrying"
		delay = max(result.delay, time.Second*15<<uint(d.attempt-1))
	}
	// Match the lease so a worker whose request outlived its lease cannot finish a later attempt.
	// A cancelled process leaves the lease for another worker to recover.
	_, err = s.db.Exec(ctx, `UPDATE notification_deliveries SET status=$3,
		available_at=now()+make_interval(secs=>$4),finished_at=CASE WHEN $3='retrying' THEN NULL ELSE now() END,
		lease_id=NULL,lease_until=NULL WHERE id=$1 AND lease_id=$2 AND status='running'`, d.id, d.lease, status, delay.Seconds())
	return err
}
