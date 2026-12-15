package inventory

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func (s *Service) PhysicalDiskHistory(ctx context.Context, organizationID, hostID, diskID, period string) (MetricHistory, error) {
	if period == "" {
		period = "10m"
	}
	span, bucket, err := metricPeriod(period, s.metricRetention)
	if err != nil {
		return MetricHistory{}, err
	}
	history := MetricHistory{BucketSeconds: int(bucket.Seconds()), RetentionDays: int(s.metricRetention.Hours() / 24), Points: []MetricPoint{}}
	err = pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var resourceID string
		err := tx.QueryRow(ctx, `SELECT r.id::text,statement_timestamp(),
			h.status<>'reachable' OR NOT h.physical_disks_current OR NOT r.present OR NOT r.observation_valid,
			(SELECT observed_at FROM resource_metric_samples WHERE resource_id=r.id
				AND observed_at<=statement_timestamp()
				AND bucket>=now()-interval '2 minutes' AND (counters->'physicalDisks') ? $3::text
				ORDER BY bucket DESC LIMIT 1)
			FROM host_connections h JOIN host_resources r ON r.host_id=h.id AND r.kind='host' AND r.external_id=h.agent_id::text
			WHERE h.organization_id=$1 AND h.id=$2
				AND h.physical_disks @> jsonb_build_array(jsonb_build_object('id',$3::text))`,
			organizationID, hostID, diskID).Scan(&resourceID, &history.To, &history.Stale, &history.LastSampleAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		history.Stale = history.Stale || history.LastSampleAt == nil || history.LastSampleAt.Before(history.To.Add(-metricStaleAfter))
		retainedSince := history.To.Add(-s.metricRetention)
		start := history.To.Add(-min(span, s.metricRetention))
		epoch := time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)
		history.From = epoch.Add(start.Sub(epoch).Truncate(bucket))
		return readDiskMetricPoints(ctx, tx, &history, resourceID, start, bucket, retainedSince, &diskID)
	})
	return history, err
}

func readDiskMetricPoints(ctx context.Context, tx pgx.Tx, history *MetricHistory, resourceID string,
	start time.Time, bucket time.Duration, retainedSince time.Time, diskID *string) error {
	rows, err := tx.Query(ctx, diskSeriesSQL, resourceID, start, history.To,
		pgtype.Interval{Microseconds: bucket.Microseconds(), Valid: true}, retainedSince, diskID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var point MetricPoint
		if err := rows.Scan(&point.At, &point.DiskReadIOPS, &point.DiskWriteIOPS, &point.DiskReadBytesPS,
			&point.DiskWriteBytesPS, &point.DiskReadLatency, &point.DiskWriteLatency, &point.DiskBusyPercent, &point.DiskQueueDepth); err != nil {
			return err
		}
		history.Points = append(history.Points, point)
	}
	return rows.Err()
}

const diskSeriesSQL = `WITH samples AS (
	SELECT observed_at,(counters->>'clockMicros')::bigint AS clock,counters->>'generation' AS generation,
		CASE WHEN $6::text IS NULL THEN counters->'datastoreIO' ELSE counters->'physicalDisks'->($6::text) END AS disk
	FROM resource_metric_samples
	WHERE resource_id=$1 AND bucket BETWEEN $2::timestamptz-interval '2 minutes' AND $3::timestamptz
		AND observed_at BETWEEN $5::timestamptz AND $3::timestamptz
	ORDER BY bucket
), baselines AS (
	SELECT observed_at,clock-lag(clock) OVER timeline AS micros,generation,lag(generation) OVER timeline AS prior_generation,
		observed_at-lag(observed_at) OVER timeline AS elapsed,disk,lag(disk) OVER timeline AS prior
	FROM samples WINDOW timeline AS (ORDER BY observed_at)
), deltas AS (
	SELECT observed_at,micros,
		(disk->>'readOperations')::bigint-(prior->>'readOperations')::bigint AS reads,
		(disk->>'writeOperations')::bigint-(prior->>'writeOperations')::bigint AS writes,
		(disk->>'readBytes')::bigint-(prior->>'readBytes')::bigint AS read_bytes,
		(disk->>'writeBytes')::bigint-(prior->>'writeBytes')::bigint AS write_bytes,
		(disk->>'readMillis')::bigint-(prior->>'readMillis')::bigint AS read_ms,
		(disk->>'writeMillis')::bigint-(prior->>'writeMillis')::bigint AS write_ms,
		(disk->>'busyMillis')::bigint-(prior->>'busyMillis')::bigint AS busy,
		(disk->>'queueMillis')::bigint-(prior->>'queueMillis')::bigint AS queue
	FROM baselines
	WHERE observed_at>=$2 AND generation=prior_generation AND disk->>'source'=prior->>'source'
		AND micros BETWEEN 1 AND 90000000 AND elapsed<=interval '90 seconds'
)
SELECT date_bin($4::interval,observed_at,timestamptz '2000-01-01 UTC'),
	1000000.0*sum(reads::float8)/sum(micros::float8),
	1000000.0*sum(writes::float8)/sum(micros::float8),
	1000000.0*sum(read_bytes::float8)/sum(micros::float8),
	1000000.0*sum(write_bytes::float8)/sum(micros::float8),
	sum(read_ms::float8)/NULLIF(sum(reads::float8),0),
	sum(write_ms::float8)/NULLIF(sum(writes::float8),0),
	100000.0*sum(least(busy::float8,micros/1000.0)) FILTER(WHERE busy>=0)/
		sum(micros::float8) FILTER(WHERE busy>=0),
	1000.0*sum(queue::float8) FILTER(WHERE queue>=0)/sum(micros::float8) FILTER(WHERE queue>=0)
FROM deltas
WHERE least(reads,writes,read_bytes,write_bytes,read_ms,write_ms)>=0
GROUP BY 1 ORDER BY 1`
