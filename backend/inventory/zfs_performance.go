package inventory

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func (s *Service) ZFSPoolHistory(ctx context.Context, organizationID, hostID, guid, period string) (MetricHistory, error) {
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
			h.status<>'reachable' OR NOT r.present OR NOT r.observation_valid OR pool->>'health' NOT IN ('ONLINE','DEGRADED'),
			(SELECT observed_at-(counters->'zfsPerformance'->>'ageMillis')::int*interval '1 millisecond'
				FROM resource_metric_samples WHERE resource_id=r.id AND bucket>=now()-interval '3 minutes'
					AND observed_at<=statement_timestamp()
					AND (counters->'zfsPerformance'->'pools') ? $3::text
				ORDER BY bucket DESC LIMIT 1)
			FROM host_connections h JOIN host_resources r ON r.host_id=h.id AND r.kind='host' AND r.external_id=h.agent_id::text
			CROSS JOIN LATERAL jsonb_array_elements(coalesce(h.capabilities->'zfs'->'pools','[]'::jsonb)) pool
			WHERE h.organization_id=$1 AND h.id=$2 AND pool->>'guid'=$3`,
			organizationID, hostID, guid).Scan(&resourceID, &history.To, &history.Stale, &history.LastSampleAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		history.Stale = history.Stale || history.LastSampleAt == nil || history.LastSampleAt.Before(history.To.Add(-metricStaleAfter))
		start := history.To.Add(-min(span, s.metricRetention))
		epoch := time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)
		history.From = epoch.Add(start.Sub(epoch).Truncate(bucket))
		rows, err := tx.Query(ctx, zfsPoolSeriesSQL, resourceID, start, history.To,
			pgtype.Interval{Microseconds: bucket.Microseconds(), Valid: true}, guid)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var point MetricPoint
			if err := rows.Scan(&point.At, &point.DiskReadIOPS, &point.DiskWriteIOPS, &point.DiskReadBytesPS,
				&point.DiskWriteBytesPS, &point.DiskReadLatency, &point.DiskWriteLatency, &point.PoolPendingIO, &point.PoolActiveIO); err != nil {
				return err
			}
			history.Points = append(history.Points, point)
		}
		return rows.Err()
	})
	return history, err
}

// An inventory request can repeat a sample in a new storage bucket. Count
// each measurement window once, at the end of the actual OpenZFS sample.
const zfsPoolSeriesSQL = `WITH windows AS (
	SELECT DISTINCT ON (counters->'zfsPerformance'->>'id')
		observed_at-(counters->'zfsPerformance'->>'ageMillis')::int*interval '1 millisecond' AS at,
		counters->'zfsPerformance'->'pools'->($5::text) AS sample
	FROM resource_metric_samples WHERE resource_id=$1
		AND bucket BETWEEN $2::timestamptz-interval '30 seconds' AND $3::timestamptz
		AND observed_at<=$3
		AND (counters->'zfsPerformance'->'pools') ? $5::text
	ORDER BY counters->'zfsPerformance'->>'id', observed_at
)
SELECT date_bin($4::interval,at,timestamptz '2000-01-01 UTC'),
	avg((sample->>'readIOPS')::float8),avg((sample->>'writeIOPS')::float8),
	avg((sample->>'readBytesPS')::float8),avg((sample->>'writeBytesPS')::float8),
	avg((sample->>'readLatencyNS')::float8)/1000000.0,avg((sample->>'writeLatencyNS')::float8)/1000000.0,
	avg((sample->>'pendingIO')::float8),avg((sample->>'activeIO')::float8)
FROM windows WHERE at BETWEEN $2 AND $3 GROUP BY 1 ORDER BY 1`
