package storage

import (
	"fmt"
	"strings"
	"testing"
)

func TestZFSVMPlacementChecksEveryDurableVdev(t *testing.T) {
	const heading = "  pool: lab\n state: ONLINE\nconfig:\n\n"
	row := func(indent int, name, state string) string {
		return fmt.Sprintf("\t%-35s  %-8s    0    0    0\n", strings.Repeat(" ", indent)+name, state)
	}
	pool := heading + row(0, "NAME", "STATE") + row(0, "lab", "ONLINE")
	mirror := row(2, "mirror-0", "ONLINE") + row(4, "/dev/sda1", "ONLINE") + row(4, "/dev/sdb1", "ONLINE")
	log := "\tlogs\n" + row(2, "/dev/sdc1", "ONLINE")
	device := func(path string) (string, bool) {
		switch path {
		case "/dev/sda1", "/dev/sda2":
			return "sda", true
		case "/dev/sdb1":
			return "sdb", true
		default:
			return path, false
		}
	}
	for _, tt := range []struct {
		name        string
		config      string
		want        ZFSVMPlacement
		unavailable bool
	}{
		{name: "mirror with independent log", config: mirror + log, want: ZFSVMPlacement{1, true}},
		{name: "same backing disk", config: strings.ReplaceAll(mirror, "sdb1", "sda2"), want: ZFSVMPlacement{0, true}},
		{name: "single special device", config: mirror + "\tspecial\t\n" + row(2, "/dev/sdc1", "ONLINE")},
		{name: "read errors", config: strings.Replace(mirror, "0    0", "4    0", 1), unavailable: true},
		{name: "replacement", config: mirror + row(6, "/dev/sdc1", "ONLINE"), unavailable: true},
		{name: "degraded member", config: strings.Replace(mirror, row(4, "/dev/sdb1", "ONLINE"), row(4, "/dev/sdb1", "OFFLINE"), 1), unavailable: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			observed := parseZFSVMPlacement(pool+tt.config+"\nerrors: No known data errors\n", device)["lab"]
			if observed == nil && tt.unavailable {
				return
			}
			if observed == nil || tt.unavailable || *observed != tt.want {
				t.Fatalf("got %+v, want %+v (unavailable: %t)", observed, tt.want, tt.unavailable)
			}
		})
	}
}

func TestVMStoragePolicySelectsOnlyPoolsWithCapacityAndRedundancy(t *testing.T) {
	gib := func(value uint64) *uint64 {
		bytes := value << 30
		return &bytes
	}
	pools := []ZFSPool{
		{GUID: "1", Health: "ONLINE", VMVolumeAvailableBytes: gib(64), VMPlacement: &ZFSVMPlacement{}},
		{GUID: "2", Health: "ONLINE", VMVolumeAvailableBytes: gib(20), VMPlacement: &ZFSVMPlacement{1, true}},
		{GUID: "3", Health: "ONLINE", VMVolumeAvailableBytes: gib(36), VMPlacement: &ZFSVMPlacement{1, false}},
	}
	fast := VMStorageRequirements{VMStorageConstraints: VMStorageConstraints{VdevFailures: 1, Media: VMStorageSolidState, MinimumFreeGiB: 4}}
	if pool, code := fast.SelectPool(pools, "", 16<<30); code != "" || pool.GUID != "2" {
		t.Fatalf("fast policy picked pool %q with error %q", pool.GUID, code)
	}
	archive := VMStorageRequirements{VMStorageConstraints: VMStorageConstraints{Media: VMStorageAny, MinimumFreeGiB: 4}, PoolGUIDs: []string{"1"}}
	if pool, code := archive.SelectPool(pools, "", 16<<30); code != "" || pool.GUID != "1" {
		t.Fatalf("archive policy picked pool %q with error %q", pool.GUID, code)
	}
	if _, code := fast.SelectPool(pools, "1", 16<<30); code != VMStoragePolicyMismatch {
		t.Fatalf("nonredundant pool returned %q", code)
	}
	if _, code := fast.SelectPool(pools, "", 17<<30); code != VMStorageCapacity {
		t.Fatalf("insufficient free space returned %q", code)
	}
}
