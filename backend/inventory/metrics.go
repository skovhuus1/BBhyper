package inventory

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

var ErrMetricPeriod = errors.New("invalid metric history period")

type MetricPoint struct {
	At               time.Time `json:"at"`
	CPUPercent       *float64  `json:"cpuPercent"`
	IOWaitPercent    *float64  `json:"ioWaitPercent"`
	MemoryBytes      *float64  `json:"memoryBytes"`
	DiskReadBytesPS  *float64  `json:"diskReadBytesPerSecond"`
	DiskWriteBytesPS *float64  `json:"diskWriteBytesPerSecond"`
	ReceiveBytesPS   *float64  `json:"receiveBytesPerSecond"`
	SendBytesPS      *float64  `json:"sendBytesPerSecond"`
	DiskReadIOPS     *float64  `json:"diskReadIOPS,omitempty"`
	DiskWriteIOPS    *float64  `json:"diskWriteIOPS,omitempty"`
	DiskReadLatency  *float64  `json:"diskReadLatencyMs,omitempty"`
	DiskWriteLatency *float64  `json:"diskWriteLatencyMs,omitempty"`
	DiskBusyPercent  *float64  `json:"diskBusyPercent,omitempty"`
	DiskQueueDepth   *float64  `json:"diskQueueDepth,omitempty"`
	PoolPendingIO    *float64  `json:"poolPendingIO,omitempty"`
	PoolActiveIO     *float64  `json:"poolActiveIO,omitempty"`
}

type MetricHistory struct {
	From          time.Time     `json:"from"`
	To            time.Time     `json:"to"`
	BucketSeconds int           `json:"bucketSeconds"`
	RetentionDays int           `json:"retentionDays"`
	LastSampleAt  *time.Time    `json:"lastSampleAt"`
	Stale         bool          `json:"stale"`
	Points        []MetricPoint `json:"points"`
}

func (s *Service) MetricHistory(ctx context.Context, organizationID, resourceID, period string) (MetricHistory, error) {
	span, bucket, err := metricPeriod(period, s.metricRetention)
	if err != nil {
		return MetricHistory{}, err
	}
	history := MetricHistory{BucketSeconds: int(bucket.Seconds()), RetentionDays: int(s.metricRetention.Hours() / 24), Points: []MetricPoint{}}
	err = pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var kind string
		err := tx.QueryRow(ctx, `SELECT r.kind,statement_timestamp(),
			h.status<>'reachable' OR NOT r.present OR NOT r.observation_valid OR CASE WHEN r.kind='storage'
				THEN coalesce(r.observed_state->>'status','unknown')<>'available'
				ELSE coalesce(r.observed_state->>'status','unknown') NOT IN ('online','running','suspended') END,
			(SELECT observed_at FROM resource_metric_samples WHERE resource_id=r.id
				AND observed_at<=statement_timestamp() ORDER BY bucket DESC LIMIT 1)
			FROM host_resources r JOIN host_connections h ON h.id=r.host_id
			WHERE h.organization_id=$1 AND r.id=$2 AND (r.kind IN ('host','vm','container')
				OR (r.kind='storage' AND r.observed_state ? 'storageFilesystem'))`,
			organizationID, resourceID).Scan(&kind, &history.To, &history.Stale, &history.LastSampleAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		retainedSince := history.To.Add(-s.metricRetention)
		start := history.To.Add(-span)
		if start.Before(retainedSince) {
			start = retainedSince
		}
		epoch := time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)
		history.From = epoch.Add(start.Sub(epoch).Truncate(bucket))
		if history.LastSampleAt != nil && history.LastSampleAt.Before(retainedSince) {
			history.LastSampleAt = nil
		}
		history.Stale = history.Stale || history.LastSampleAt == nil || history.LastSampleAt.Before(history.To.Add(-metricStaleAfter))

		if kind == "storage" {
			return readDiskMetricPoints(ctx, tx, &history, resourceID, start, bucket, retainedSince, nil)
		}
		rows, err := tx.Query(ctx, metricSeriesSQL, resourceID, start, history.To,
			pgtype.Interval{Microseconds: bucket.Microseconds(), Valid: true}, retainedSince)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var point MetricPoint
			if err := rows.Scan(&point.At, &point.CPUPercent, &point.IOWaitPercent, &point.MemoryBytes, &point.DiskReadBytesPS, &point.DiskWriteBytesPS,
				&point.ReceiveBytesPS, &point.SendBytesPS); err != nil {
				return err
			}
			history.Points = append(history.Points, point)
		}
		return rows.Err()
	})
	return history, err
}

func metricPeriod(period string, retention time.Duration) (span, bucket time.Duration, err error) {
	switch period {
	case "10m":
		return 10 * time.Minute, 30 * time.Second, nil
	case "", "1h":
		return time.Hour, time.Minute, nil
	case "24h":
		return 24 * time.Hour, 5 * time.Minute, nil
	case "7d":
		return 7 * 24 * time.Hour, 30 * time.Minute, nil
	case "retained":
		return retention, max(time.Hour, (retention+240*time.Hour-1)/(240*time.Hour)*time.Hour), nil
	default:
		return 0, 0, ErrMetricPeriod
	}
}

// Use the last observation before the visible range as a baseline if it is still retained.
// Each counter family is checked separately because devices can change while a guest keeps running.
const metricSeriesSQL = `WITH samples AS (
	SELECT observed_at,counters,lag(counters) OVER timeline AS prior,lag(observed_at) OVER timeline AS prior_at
	FROM resource_metric_samples
	WHERE resource_id=$1 AND bucket BETWEEN $2::timestamptz-interval '2 minutes' AND $3::timestamptz
		AND observed_at BETWEEN $5::timestamptz AND $3::timestamptz
	WINDOW timeline AS (ORDER BY bucket)
), elapsed AS (
	SELECT observed_at,counters,prior,prior_at,
		(counters->>'clockMicros')::bigint-(prior->>'clockMicros')::bigint AS microseconds
	FROM samples
), matched AS (
	SELECT observed_at,counters,microseconds,
		CASE WHEN counters->>'generation'=prior->>'generation'
			AND microseconds BETWEEN 1 AND 90000000
			AND observed_at-prior_at<=interval '90 seconds' THEN prior END AS prior
	FROM elapsed
	WHERE observed_at>=$2
), deltas AS (
	SELECT observed_at,microseconds,(counters->>'memoryBytes')::bigint AS memory,
		(counters->'cpu'->>'busy')::bigint-(prior->'cpu'->>'busy')::bigint AS cpu_busy,
		(counters->'cpu'->>'total')::bigint-(prior->'cpu'->>'total')::bigint AS cpu_total,
		(counters->'cpu'->>'ioWait')::bigint-(prior->'cpu'->>'ioWait')::bigint AS cpu_iowait,
		CASE WHEN counters->'disk'->>'source'=prior->'disk'->>'source'
			THEN (counters->'disk'->>'input')::bigint-(prior->'disk'->>'input')::bigint END AS disk_read,
		CASE WHEN counters->'disk'->>'source'=prior->'disk'->>'source'
			THEN (counters->'disk'->>'output')::bigint-(prior->'disk'->>'output')::bigint END AS disk_write,
		CASE WHEN counters->'network'->>'source'=prior->'network'->>'source'
			THEN (counters->'network'->>'input')::bigint-(prior->'network'->>'input')::bigint END AS net_in,
		CASE WHEN counters->'network'->>'source'=prior->'network'->>'source'
			THEN (counters->'network'->>'output')::bigint-(prior->'network'->>'output')::bigint END AS net_out
	FROM matched
)
SELECT date_bin($4::interval,observed_at,timestamptz '2000-01-01 UTC'),
	100.0*sum(least(cpu_busy,cpu_total)::float8) FILTER(WHERE cpu_total>0 AND cpu_busy>=0)
		/sum(cpu_total::float8) FILTER(WHERE cpu_total>0 AND cpu_busy>=0),
	100.0*sum(cpu_iowait::float8) FILTER(WHERE cpu_total>0 AND cpu_iowait BETWEEN 0 AND cpu_total)
		/sum(cpu_total::float8) FILTER(WHERE cpu_total>0 AND cpu_iowait BETWEEN 0 AND cpu_total),
	avg(memory::float8),
	1000000.0*sum(disk_read::float8) FILTER(WHERE disk_read>=0 AND disk_write>=0)
		/sum(microseconds::float8) FILTER(WHERE disk_read>=0 AND disk_write>=0),
	1000000.0*sum(disk_write::float8) FILTER(WHERE disk_read>=0 AND disk_write>=0)
		/sum(microseconds::float8) FILTER(WHERE disk_read>=0 AND disk_write>=0),
	1000000.0*sum(net_in::float8) FILTER(WHERE net_in>=0 AND net_out>=0)
		/sum(microseconds::float8) FILTER(WHERE net_in>=0 AND net_out>=0),
	1000000.0*sum(net_out::float8) FILTER(WHERE net_in>=0 AND net_out>=0)
		/sum(microseconds::float8) FILTER(WHERE net_in>=0 AND net_out>=0)
FROM deltas GROUP BY 1 ORDER BY 1`

func (s *Service) PruneMetricHistory(ctx context.Context, log *slog.Logger) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		prune, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := s.pruneMetricHistory(prune)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Error("could not trim metric history", "error", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) pruneMetricHistory(ctx context.Context) error {
	window := pgtype.Interval{Microseconds: s.metricRetention.Microseconds(), Valid: true}
	for {
		tag, err := s.db.Exec(ctx, `WITH expired AS (
			SELECT resource_id,bucket FROM resource_metric_samples WHERE observed_at<now()-$1::interval
			ORDER BY observed_at LIMIT 5000 FOR UPDATE SKIP LOCKED
		)
		DELETE FROM resource_metric_samples m USING expired e WHERE m.resource_id=e.resource_id AND m.bucket=e.bucket`, window)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
	}
}
