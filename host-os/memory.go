package hostos

import (
	"math"
	"os"
	"strconv"
	"strings"
)

// ReadMemory obtains Linux host memory in bytes. Usage excludes the memory
// the kernel estimates can be made available without swapping.
func ReadMemory() (used, total *int64) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return nil, nil
	}
	var available *int64
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[2] != "kB" || (fields[0] != "MemTotal:" && fields[0] != "MemAvailable:") {
			continue
		}
		kb, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		if fields[0] == "MemTotal:" {
			total = memoryBytes(kb)
		} else {
			available = memoryBytes(kb)
		}
	}
	if total != nil && available != nil && *available <= *total {
		value := *total - *available
		used = &value
	}
	return used, total
}

func memoryBytes(kilobytes uint64) *int64 {
	if kilobytes > math.MaxInt64/1024 {
		return nil
	}
	value := int64(kilobytes * 1024)
	return &value
}
