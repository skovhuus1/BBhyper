package agent

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

func physicalDiskCounters(inventory *DiskInventory) map[string]PhysicalDiskCounters {
	if inventory == nil {
		return nil
	}
	result := make(map[string]PhysicalDiskCounters)
	for _, disk := range inventory.Devices {
		if len(result) == 256 {
			break
		}
		if sample, ok := readPhysicalDiskCounters(disk); ok {
			result[disk.ID] = sample
		}
	}
	return result
}

func readPhysicalDiskCounters(disk Disk) (PhysicalDiskCounters, bool) {
	if len(disk.blockSequences) == 0 || len(disk.Namespaces) > len(disk.blockSequences) {
		return PhysicalDiskCounters{}, false
	}
	var totals [8]int64
	sources := make([]string, 0, len(disk.blockSequences))
	for name, sequence := range disk.blockSequences {
		block := filepath.Join("/sys/class/block", name)
		sequencePath := filepath.Join(block, "diskseq")
		if sequence == "" || metricFile(sequencePath) != sequence {
			return PhysicalDiskCounters{}, false
		}
		counters, ok := parsePhysicalDiskCounters(metricFile(filepath.Join(block, "stat")))
		if !ok || metricFile(sequencePath) != sequence {
			return PhysicalDiskCounters{}, false
		}
		for i, value := range counters {
			if totals[i] > math.MaxInt64-value {
				return PhysicalDiskCounters{}, false
			}
			totals[i] += value
		}
		sources = append(sources, name+":"+sequence)
	}
	slices.Sort(sources)
	result := PhysicalDiskCounters{
		Source: metricKey(sources...), ReadOperations: totals[0], WriteOperations: totals[1],
		ReadBytes: totals[2], WriteBytes: totals[3], ReadMillis: totals[4], WriteMillis: totals[5],
		QueueMillis: &totals[7],
	}
	// Namespaces can be busy at the same time. Their busy durations cannot be added.
	if len(sources) == 1 {
		result.BusyMillis = &totals[6]
	}
	return result, true
}

func datastoreCounters(clock metricClock, device string, mountID uint64) *MetricCounters {
	if device == "" {
		return nil
	}
	block, err := filepath.EvalSymlinks(filepath.Join("/sys/dev/block", device))
	if err != nil || metricFile(filepath.Join(block, "dev")) != device {
		return nil
	}
	sequencePath := filepath.Join(block, "diskseq")
	if _, err := os.Stat(filepath.Join(block, "partition")); err == nil {
		sequencePath = filepath.Join(filepath.Dir(block), "diskseq")
	}
	sequence := metricFile(sequencePath)
	counters, ok := parsePhysicalDiskCounters(metricFile(filepath.Join(block, "stat")))
	if !ok || sequence == "" || metricFile(sequencePath) != sequence || metricFile(filepath.Join(block, "dev")) != device {
		return nil
	}
	return validCounters(&MetricCounters{Generation: metricKey(clock.bootID), ClockMicros: clock.micros,
		DatastoreIO: &PhysicalDiskCounters{
			Source: metricKey(block, device, sequence, strconv.FormatUint(mountID, 10)), ReadOperations: counters[0], WriteOperations: counters[1],
			ReadBytes: counters[2], WriteBytes: counters[3], ReadMillis: counters[4], WriteMillis: counters[5],
			BusyMillis: &counters[6], QueueMillis: &counters[7],
		},
	})
}

func parsePhysicalDiskCounters(data string) ([8]int64, bool) {
	var counters [8]int64
	fields := strings.Fields(data)
	if len(fields) < 11 {
		return counters, false
	}
	for i, index := range [8]int{0, 4, 2, 6, 3, 7, 9, 10} {
		value := metricNumber(fields[index])
		if value == nil {
			return counters, false
		}
		counters[i] = *value
	}
	if counters[2] > math.MaxInt64/512 || counters[3] > math.MaxInt64/512 {
		return counters, false
	}
	// Linux block accounting reports sectors of 512 bytes, independent of drive sector size.
	counters[2] *= 512
	counters[3] *= 512
	return counters, true
}
