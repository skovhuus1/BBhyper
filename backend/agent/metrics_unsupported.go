//go:build !linux

package agent

import (
	"context"

	"virtualization-platform/compute-engine"
)

func readMetricClock() metricClock { return metricClock{} }

func hostCounters(metricClock, *int64) *MetricCounters { return nil }

func vmCounters(metricClock, compute.Definition) *MetricCounters { return nil }

func containerCounters(context.Context, metricClock, string, string) *MetricCounters { return nil }
