package agent

import (
	"context"
	"sync/atomic"
	"time"

	"virtualization-platform/compute-engine"
	"virtualization-platform/storage-engine"
)

const (
	zfsPerformanceInterval = 30 * time.Second
	zfsPerformanceMaxAge   = 65 * time.Second
)

type ZFSPerformanceSample struct {
	ID        string                                `json:"id"`
	AgeMillis int64                                 `json:"ageMillis"`
	Pools     map[string]storage.ZFSPoolPerformance `json:"pools"`
}

func (s ZFSPerformanceSample) valid() bool {
	if !ValidID(s.ID) || s.AgeMillis < 0 || s.AgeMillis >= zfsPerformanceMaxAge.Milliseconds() ||
		len(s.Pools) == 0 || len(s.Pools) > storage.MaxZFSPoolSamples {
		return false
	}
	for guid, pool := range s.Pools {
		if !storage.ValidZFSGUID(guid) || !pool.Valid() {
			return false
		}
	}
	return true
}

type zfsPerformanceObservation struct {
	id    string
	at    time.Time
	pools map[string]storage.ZFSPoolPerformance
}

// ZFSPerformanceMonitor keeps the OpenZFS sampling window off the inventory request path.
type ZFSPerformanceMonitor struct {
	latest atomic.Pointer[zfsPerformanceObservation]
}

func (m *ZFSPerformanceMonitor) Run(ctx context.Context) {
	for ctx.Err() == nil {
		pools, err := storage.ReadZFSPoolPerformance(ctx, zfsPerformanceInterval)
		if err == nil && len(pools) > 0 {
			m.latest.Store(&zfsPerformanceObservation{id: compute.NewID(), at: time.Now(), pools: pools})
			continue
		}
		m.latest.Store(nil)
		timer := time.NewTimer(zfsPerformanceInterval)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
		}
	}
}

func (m *ZFSPerformanceMonitor) inventory(zfs storage.ZFSInventory) *ZFSPerformanceSample {
	if m == nil || zfs.State != "available" {
		return nil
	}
	sample := m.latest.Load()
	if sample == nil {
		return nil
	}
	age := time.Since(sample.at)
	if age >= zfsPerformanceMaxAge {
		return nil
	}
	pools := make(map[string]storage.ZFSPoolPerformance)
	for _, pool := range zfs.Pools {
		if measurement, exists := sample.pools[pool.GUID]; exists && (pool.Health == "ONLINE" || pool.Health == "DEGRADED") {
			pools[pool.GUID] = measurement
		}
	}
	if len(pools) == 0 {
		return nil
	}
	return &ZFSPerformanceSample{ID: sample.id, AgeMillis: age.Milliseconds(), Pools: pools}
}
