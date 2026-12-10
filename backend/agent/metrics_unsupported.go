//go:build !linux

package agent

import (
	"context"

	"virtualization-platform/compute-engine"
)

func readMetricClock() metricClock { return metricClock{} }

func hostCounters(metricClock, *int64, *DiskInventory) *MetricCounters { return nil }

func datastoreCounters(metricClock, string, uint64) *MetricCounters { return nil }

func vmCounters(metricClock, compute.Definition) *MetricCounters { return nil }

func containerCounters(context.Context, metricClock, string, string) *MetricCounters { return nil }
