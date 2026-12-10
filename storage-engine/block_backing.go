package storage

import (
	"path"
	"regexp"
	"slices"
)

// BlockBacking describes the kernel block device under a filesystem and any
// underlying disks visible to this host. A hardware RAID controller can hide
// its member disks, so the kernel view is not proof of a physical slot.
type BlockBacking struct {
	Device string   `json:"device"`
	Disks  []string `json:"disks,omitempty"`
}

var observedBlockPath = regexp.MustCompile(`^/dev/[a-zA-Z0-9][a-zA-Z0-9._+/!-]{0,249}$`)

func validObservedBlockPath(value string) bool {
	return observedBlockPath.MatchString(value) && path.Clean(value) == value
}

func ValidBackingDisks(disks []string) bool {
	for i, disk := range disks {
		if !validObservedBlockPath(disk) || i > 0 && disk <= disks[i-1] {
			return false
		}
	}
	return true
}

func (b BlockBacking) Valid() bool {
	return validObservedBlockPath(b.Device) && ValidBackingDisks(b.Disks)
}

func sortBackingDisks(disks []string) []string {
	slices.Sort(disks)
	return slices.Compact(disks)
}
