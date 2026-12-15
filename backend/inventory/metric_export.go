package inventory

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"virtualization-platform/backend/agent"
)

const metricStaleAfter = 90 * time.Second

type ExportedResourceMetrics struct {
	ResourceID   string
	Kind         string
	HostID       string
	LastSampleAt *time.Time
	Available    bool
	Values       MetricPoint
}

func (s *Service) ExportResourceMetrics(ctx context.Context, organizationID string) ([]ExportedResourceMetrics, error) {
	window := pgtype.Interval{Microseconds: s.metricRetention.Microseconds(), Valid: true}
	rows, err := s.db.Query(ctx, `SELECT r.id::text,r.kind,h.id::text,latest.observed_at,
		coalesce(h.status='reachable' AND r.observation_valid
			AND r.observed_state->>'status' IN ('online','running','suspended')
			AND r.observed_at=latest.observed_at AND latest.observed_at>=statement_timestamp()-$3::interval,false),
		latest.counters,previous.observed_at,previous.counters
	FROM host_resources r JOIN host_connections h ON h.id=r.host_id
	LEFT JOIN LATERAL (
		SELECT bucket,observed_at,counters FROM resource_metric_samples
		WHERE resource_id=r.id AND bucket>=statement_timestamp()-$2::interval-interval '30 seconds'
			AND observed_at BETWEEN statement_timestamp()-$2::interval AND statement_timestamp()
		ORDER BY bucket DESC LIMIT 1
	) latest ON true
	LEFT JOIN LATERAL (
		SELECT observed_at,counters FROM resource_metric_samples
		WHERE resource_id=r.id AND bucket<latest.bucket AND bucket>=latest.bucket-$3::interval-interval '30 seconds'
			AND observed_at>=statement_timestamp()-$2::interval
		ORDER BY bucket DESC LIMIT 1
	) previous ON true
	WHERE h.organization_id=$1 AND r.present AND r.kind IN ('host','vm','container')
	ORDER BY r.kind,r.id`, organizationID, window, pgtype.Interval{Microseconds: metricStaleAfter.Microseconds(), Valid: true})
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []ExportedResourceMetrics
	for rows.Next() {
		var resource ExportedResourceMetrics
		var latest, previous *agent.MetricCounters
		var previousAt *time.Time
		if err := rows.Scan(&resource.ResourceID, &resource.Kind, &resource.HostID, &resource.LastSampleAt,
			&resource.Available, &latest, &previousAt, &previous); err != nil {
			return nil, err
		}
		resource.Available = resource.Available && latest != nil && latest.Valid()
		if resource.Available {
			resource.Values = liveMetricValues(*resource.LastSampleAt, latest, previousAt, previous)
		}
		result = append(result, resource)
	}
	return result, rows.Err()
}

func liveMetricValues(at time.Time, latest *agent.MetricCounters, previousAt *time.Time, previous *agent.MetricCounters) MetricPoint {
	result := MetricPoint{At: at}
	if latest.MemoryBytes != nil {
		value := float64(*latest.MemoryBytes)
		result.MemoryBytes = &value
	}
	if previous == nil || previousAt == nil || latest.Generation != previous.Generation {
		return result
	}
	clock := latest.ClockMicros - previous.ClockMicros
	wall := at.Sub(*previousAt)
	if clock <= 0 || clock > metricStaleAfter.Microseconds() || wall <= 0 || wall > metricStaleAfter {
		return result
	}
	if latest.CPU != nil && previous.CPU != nil {
		busy := latest.CPU.Busy - previous.CPU.Busy
		total := latest.CPU.Total - previous.CPU.Total
		if busy >= 0 && total > 0 {
			value := 100 * float64(min(busy, total)) / float64(total)
			result.CPUPercent = &value
		}
		if total > 0 && latest.CPU.IOWait != nil && previous.CPU.IOWait != nil {
			wait := *latest.CPU.IOWait - *previous.CPU.IOWait
			if wait >= 0 && wait <= total {
				value := 100 * float64(wait) / float64(total)
				result.IOWaitPercent = &value
			}
		}
	}
	seconds := float64(clock) / 1e6
	result.DiskReadBytesPS, result.DiskWriteBytesPS = bytesPerSecond(latest.Disk, previous.Disk, seconds)
	result.ReceiveBytesPS, result.SendBytesPS = bytesPerSecond(latest.Network, previous.Network, seconds)
	return result
}

func bytesPerSecond(latest, previous *agent.ByteCounters, seconds float64) (input, output *float64) {
	if latest == nil || previous == nil || latest.Source != previous.Source || latest.Input < previous.Input || latest.Output < previous.Output {
		return nil, nil
	}
	in, out := float64(latest.Input-previous.Input)/seconds, float64(latest.Output-previous.Output)/seconds
	return &in, &out
}
