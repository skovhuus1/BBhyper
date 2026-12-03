package agent

import "virtualization-platform/compute-engine"

// MetricCounters carries Linux counters over the existing authenticated inventory connection.
// The manager uses the monotonic clock and generation to avoid converting restarts and resets into rates.
type MetricCounters struct {
	Generation  string             `json:"generation"`
	ClockMicros int64              `json:"clockMicros"`
	CPU         *ProcessorCounters `json:"cpu,omitempty"`
	MemoryBytes *int64             `json:"memoryBytes,omitempty"`
	Disk        *ByteCounters      `json:"disk,omitempty"`
	Network     *ByteCounters      `json:"network,omitempty"`
}

type ProcessorCounters struct {
	Busy   int64  `json:"busy"`
	Total  int64  `json:"total"`
	IOWait *int64 `json:"ioWait,omitempty"`
}

type ByteCounters struct {
	Source string `json:"source"`
	Input  int64  `json:"input"`
	Output int64  `json:"output"`
}

func (m MetricCounters) Valid() bool {
	if !compute.ValidMediaDigest(m.Generation) || m.ClockMicros <= 0 ||
		(m.CPU == nil && m.MemoryBytes == nil && m.Disk == nil && m.Network == nil) {
		return false
	}
	if (m.CPU != nil && (m.CPU.Busy < 0 || m.CPU.Total <= 0)) ||
		(m.MemoryBytes != nil && *m.MemoryBytes < 0) {
		return false
	}
	if m.CPU != nil && m.CPU.IOWait != nil && (*m.CPU.IOWait < 0 || *m.CPU.IOWait > m.CPU.Total) {
		return false
	}
	for _, counter := range []*ByteCounters{m.Disk, m.Network} {
		if counter != nil && (!compute.ValidMediaDigest(counter.Source) || counter.Input < 0 || counter.Output < 0) {
			return false
		}
	}
	return true
}

type metricClock struct {
	bootID string
	micros int64
}
