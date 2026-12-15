package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync/atomic"
	"time"
)

type Disk struct {
	SlotFault      *bool    `json:"slotFault,omitempty"`
	ID             string   `json:"id"`
	Device         string   `json:"device"`
	Model          string   `json:"model,omitempty"`
	Serial         string   `json:"serial,omitempty"`
	WWN            string   `json:"wwn,omitempty"`
	Transport      string   `json:"transport,omitempty"`
	Path           string   `json:"path,omitempty"`
	Slot           string   `json:"slot,omitempty"`
	Controller     string   `json:"controller,omitempty"`
	Arrays         []string `json:"arrays,omitempty"`
	Namespaces     []string `json:"namespaces,omitempty"`
	SizeBytes      uint64   `json:"sizeBytes,omitempty"`
	SMART          *bool    `json:"smartPassed"`
	blockSequences map[string]string
}

type DiskInventory struct {
	SampleID   string `json:"sampleId"`
	AgeSeconds int64  `json:"ageSeconds"`
	Devices    []Disk `json:"devices"`
}

const diskScanInterval = 2 * time.Minute
const MaxDiskInventoryAge = 6 * time.Minute

func (d DiskInventory) valid() bool {
	if !validLabel(d.SampleID, 64) || d.AgeSeconds < 0 || d.AgeSeconds >= int64(MaxDiskInventoryAge/time.Second) || d.Devices == nil {
		return false
	}
	seen := make(map[string]bool, len(d.Devices))
	for _, disk := range d.Devices {
		_, err := hex.DecodeString(disk.ID)
		if disk.SlotFault != nil && disk.Slot == "" || len(disk.ID) != 64 || err != nil || seen[disk.ID] || !validLabel(disk.Device, 256) {
			return false
		}
		seen[disk.ID] = true
		for _, value := range []string{disk.Model, disk.Serial, disk.WWN, disk.Transport, disk.Path, disk.Slot, disk.Controller} {
			if value != "" && !validLabel(value, 256) {
				return false
			}
		}
		for _, array := range disk.Arrays {
			if !validLabel(array, 256) {
				return false
			}
		}
		for _, namespace := range disk.Namespaces {
			if !validLabel(namespace, 256) {
				return false
			}
		}
	}
	return true
}

type diskSample struct {
	id      string
	started time.Time
	devices []Disk
}

// DiskMonitor keeps potentially slow disk probes off the request path.
type DiskMonitor struct {
	latest atomic.Pointer[diskSample]
}

func (m *DiskMonitor) Run(ctx context.Context) {
	timer := time.NewTicker(diskScanInterval)
	defer timer.Stop()
	for ctx.Err() == nil {
		started := time.Now()
		scan, cancel := context.WithTimeout(ctx, diskScanInterval)
		disks, err := readDisks(scan)
		cancel()
		if err != nil {
			m.latest.Store(nil)
		} else {
			m.latest.Store(&diskSample{id: rand.Text(), started: started, devices: disks})
		}
		select {
		case <-timer.C:
		case <-ctx.Done():
			return
		}
	}
}

func (m *DiskMonitor) inventory() *DiskInventory {
	if m == nil {
		return nil
	}
	sample := m.latest.Load()
	if sample == nil {
		return nil
	}
	age := time.Since(sample.started)
	if age >= MaxDiskInventoryAge {
		return nil
	}
	return &DiskInventory{SampleID: sample.id, AgeSeconds: int64(age / time.Second), Devices: sample.devices}
}
