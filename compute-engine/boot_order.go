package compute

import (
	"strconv"
	"strings"
)

// BootOrder is a three-device priority list. The empty value preserves the existing boot policy.
type BootOrder string

const (
	BootDisk = "disk"
	BootCD   = "cdrom"
	BootPXE  = "network"
)

func (order BootOrder) Valid() bool {
	if order == "" {
		return true
	}
	devices := strings.Split(string(order), ",")
	if len(devices) != 3 {
		return false
	}
	seen := make(map[string]bool, len(devices))
	for _, device := range devices {
		switch device {
		case BootDisk, BootCD, BootPXE:
			if seen[device] {
				return false
			}
			seen[device] = true
		default:
			return false
		}
	}
	return true
}

func (order BootOrder) indexes(hasMedia, hasNetwork bool) map[string]string {
	if order == "" {
		if hasMedia {
			return map[string]string{BootCD: "1", BootDisk: "2"}
		}
		return map[string]string{BootDisk: "1"}
	}
	indexes := make(map[string]string, 3)
	for _, device := range strings.Split(string(order), ",") {
		if (device == BootCD && !hasMedia) || (device == BootPXE && !hasNetwork) {
			continue
		}
		indexes[device] = strconv.Itoa(len(indexes) + 1)
	}
	return indexes
}
