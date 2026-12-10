package agent

import "virtualization-platform/compute-engine"

// MetricCounters carries Linux counters over the existing authenticated inventory connection.
// The manager uses the monotonic clock and generation to avoid converting restarts and resets into rates.
type MetricCounters struct {
	Generation     string                          `json:"generation"`
	ClockMicros    int64                           `json:"clockMicros"`
	CPU            *ProcessorCounters              `json:"cpu,omitempty"`
	MemoryBytes    *int64                          `json:"memoryBytes,omitempty"`
	Disk           *ByteCounters                   `json:"disk,omitempty"`
	Network        *ByteCounters                   `json:"network,omitempty"`
	PhysicalDisks  map[string]PhysicalDiskCounters `json:"physicalDisks,omitempty"`
	DatastoreIO    *PhysicalDiskCounters           `json:"datastoreIO,omitempty"`
	ZFSPerformance *ZFSPerformanceSample           `json:"zfsPerformance,omitempty"`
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

type PhysicalDiskCounters struct {
	Source          string `json:"source"`
	ReadOperations  int64  `json:"readOperations"`
	WriteOperations int64  `json:"writeOperations"`
	ReadBytes       int64  `json:"readBytes"`
	WriteBytes      int64  `json:"writeBytes"`
	ReadMillis      int64  `json:"readMillis"`
	WriteMillis     int64  `json:"writeMillis"`
	BusyMillis      *int64 `json:"busyMillis,omitempty"`
	QueueMillis     *int64 `json:"queueMillis,omitempty"`
}

func (m MetricCounters) Valid() bool {
	if !compute.ValidMediaDigest(m.Generation) || m.ClockMicros <= 0 ||
		(m.CPU == nil && m.MemoryBytes == nil && m.Disk == nil && m.Network == nil && len(m.PhysicalDisks) == 0 && m.DatastoreIO == nil && m.ZFSPerformance == nil) ||
		len(m.PhysicalDisks) > 256 {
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
	for id, disk := range m.PhysicalDisks {
		if !compute.ValidMediaDigest(id) || !disk.valid() {
			return false
		}
	}
	return (m.DatastoreIO == nil || m.DatastoreIO.valid()) && (m.ZFSPerformance == nil || m.ZFSPerformance.valid())
}

func (d PhysicalDiskCounters) valid() bool {
	return compute.ValidMediaDigest(d.Source) &&
		d.ReadOperations >= 0 && d.WriteOperations >= 0 && d.ReadBytes >= 0 && d.WriteBytes >= 0 &&
		d.ReadMillis >= 0 && d.WriteMillis >= 0 && (d.BusyMillis == nil || *d.BusyMillis >= 0) &&
		(d.QueueMillis == nil || *d.QueueMillis >= 0)
}

type metricClock struct {
	bootID string
	micros int64
}
