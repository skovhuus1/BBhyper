package storage

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestZFSPoolCreationBindsTheSelectedDiskRevisions(t *testing.T) {
	first := ZFSPoolDiskRef{ID: strings.Repeat("a", 64), Revision: strings.Repeat("1", 64)}
	second := ZFSPoolDiskRef{ID: strings.Repeat("b", 64), Revision: strings.Repeat("2", 64)}
	disks := ZFSPoolCandidates{Disks: []ZFSPoolDisk{
		{ZFSPoolDiskRef: first, Device: "/dev/sdb", ByID: "/dev/disk/by-id/wwn-one", SizeBytes: 2 << 40},
		{ZFSPoolDiskRef: second, Device: "/dev/sdc", ByID: "/dev/disk/by-id/wwn-two", SizeBytes: 2 << 40},
	}}
	plan := ZFSPoolCreatePlan{Name: "testpool", Layout: "mirror", Disks: []ZFSPoolDiskRef{first, second}}
	if !plan.Valid() || !disks.Valid() {
		t.Fatal("valid mirror was rejected")
	}
	paths, err := resolveZFSPoolDisks(plan, disks)
	if err != nil || !slices.Equal(paths, []string{disks.Disks[0].ByID, disks.Disks[1].ByID}) {
		t.Fatalf("plan did not select the exact stable links: %v, %v", paths, err)
	}
	for _, block := range []string{"in_use", "identity_conflict", "signature", "readonly"} {
		disks.Disks[1].Blocked = block
		if _, err := resolveZFSPoolDisks(plan, disks); !errors.Is(err, ErrZFSPoolDiskChanged) {
			t.Fatalf("allowed a disk reported as %s: %v", block, err)
		}
	}
	disks.Disks[1].Blocked = ""
	disks.Disks[1].Revision = first.Revision
	if _, err := resolveZFSPoolDisks(plan, disks); !errors.Is(err, ErrZFSPoolDiskChanged) {
		t.Fatalf("the replaced disk was accepted: %v", err)
	}
	plan.Disks[1] = first
	if plan.Valid() {
		t.Fatal("the same disk was accepted twice")
	}
	plan.Disks[1], plan.Name = second, "mirror-backup"
	if plan.Valid() {
		t.Fatal("a reserved OpenZFS pool name was accepted")
	}
}

func TestZFSCacheEntryBindsPoolAndGUID(t *testing.T) {
	data := "first:\n    pool_guid: 18\n    config:\n        pool_guid: 59\nsecond:\n    pool_guid: 59\n"
	if !zfsCacheEntry(data, ZFSPool{Name: "second", GUID: "59"}) {
		t.Fatal("cached pool was not found")
	}
	if zfsCacheEntry(data, ZFSPool{Name: "first", GUID: "59"}) || zfsCacheEntry(data, ZFSPool{Name: "ghost", GUID: "59"}) {
		t.Fatal("a neighbouring or nested GUID was attributed to another pool")
	}
}
