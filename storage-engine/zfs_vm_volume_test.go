package storage

import (
	"bytes"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestVMVolumeRequiresLocalOwnerAndMatchingGUID(t *testing.T) {
	const id = "40f01c7a-14f8-45df-8ee8-365d8dfca102"
	target := vmVolumeTarget{pool: ZFSPool{GUID: "100"}, name: "test/bbhyper-vm-" + id, vmID: id}
	output := "guid\t200\t-\n" +
		"type\tvolume\t-\n" +
		"volsize\t16777216\tlocal\n" +
		"volblocksize\t16384\tlocal\n" +
		"volmode\tdev\tlocal\n" +
		"readonly\toff\tdefault\n" +
		"usedbydataset\t48000\t-\n" +
		"org.bbhyper:vm-disk\t" + id + "\tlocal\n"
	got, err := target.parse(output, "200")
	if err != nil || got.Ref != (VMVolumeRef{PoolGUID: "100", VolumeGUID: "200"}) ||
		got.Dataset != target.name || got.SizeBytes != 16<<20 || got.AllocatedBytes != 48000 || got.ReadOnly {
		t.Fatalf("read a managed volume: %+v, %v", got, err)
	}
	for _, row := range []struct {
		name string
		from string
		to   string
	}{
		{"different GUID", "guid\t200", "guid\t201"},
		{"inherited owner", id + "\tlocal", id + "\tinherited from test"},
		{"incorrect owner", id + "\tlocal", "40f01c7a-14f8-45df-8ee8-365d8dfca103\tlocal"},
		{"filesystem", "type\tvolume", "type\tfilesystem"},
		{"volume mode changed", "volmode\tdev", "volmode\tnone"},
	} {
		t.Run(row.name, func(t *testing.T) {
			_, err := target.parse(strings.Replace(output, row.from, row.to, 1), "200")
			if !errors.Is(err, ErrVMVolumeChanged) {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
}

func testNativeVMVolume(t *testing.T, run func(string, ...string) string, name, poolGUID string) {
	const vmID = "dd72d548-a130-4016-a951-3ccd8e3f6ad3"
	const originalSize, grownSize = 16 << 20, 32 << 20
	ctx := t.Context()
	dataset := name + "/bbhyper-vm-" + vmID
	run("zfs", "create", "-s", "-V", "16M", "-o", "volmode=none", dataset)
	if _, err := CreateVMVolume(ctx, vmID, poolGUID, originalSize); !errors.Is(err, ErrVMVolumeChanged) {
		t.Fatalf("accepted a foreign volume: %v", err)
	}
	run("zfs", "destroy", dataset)
	constraints := VMStorageConstraints{Media: VMStorageAny, VdevFailures: 2}
	if _, err := CreateVMVolumeForPolicy(ctx, vmID, poolGUID, originalSize, constraints); !errors.Is(err, ErrVMStoragePolicyMismatch) {
		t.Fatalf("two-way mirror accepted a policy requiring two failures: %v", err)
	}
	constraints.VdevFailures, constraints.MinimumFreeGiB = 1, 1
	if _, err := CreateVMVolumeForPolicy(ctx, vmID, poolGUID, originalSize, constraints); !errors.Is(err, ErrVMVolumeCapacity) {
		t.Fatalf("small pool accepted a policy requiring 1 GiB headroom: %v", err)
	}
	constraints.MinimumFreeGiB = 0
	first, err := CreateVMVolumeForPolicy(ctx, vmID, poolGUID, originalSize, constraints)
	if err != nil || first.Dataset != dataset || !first.Ref.Valid() || first.SizeBytes != originalSize {
		t.Fatalf("create managed volume: %+v, %v", first, err)
	}
	file, err := OpenVMVolumeDevice(ctx, vmID, first.Ref, originalSize)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("BBHyper native disk contents")
	if _, err := file.WriteAt(data, 4096); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	point, clone := dataset+"@observed", name+"/observed-clone"
	run("zfs", "snapshot", point)
	run("zfs", "hold", "bbhyper-test", point)
	run("zfs", "bookmark", point, dataset+"#observed")
	run("zfs", "clone", "-o", "volmode=none", "-o", "refreservation=none", point, clone)
	expected := map[string]VMVolumeRef{vmID: first.Ref}
	assertDependencies := func(want DiskSnapshotDependencies) {
		t.Helper()
		view, found := ObserveVMVolumeStorage(ctx, expected)[vmID]
		if !found || view.AllocatedBytes == nil || view.SnapshotDependencies != want {
			t.Fatalf("unexpected native dependencies: %+v (wanted %+v)", view, want)
		}
	}
	assertDependencies(DiskSnapshotDependencies{Snapshots: 1, WithClones: 1, WithHolds: 1, Bookmarks: 1})
	run("zfs", "destroy", clone)
	run("zfs", "release", "bbhyper-test", point)
	run("zfs", "destroy", dataset+"#observed")
	run("zfs", "destroy", point)
	assertDependencies(DiskSnapshotDependencies{})
	reserved := run("zfs", "get", "-Hp", "-o", "value", "refreservation", dataset)
	if reserved == "0" || reserved == "none" || reserved == "-" {
		t.Fatalf("capacity was not reserved: %q", reserved)
	}
	replayed, err := CreateVMVolumeForPolicy(ctx, vmID, poolGUID, originalSize, constraints)
	if err != nil || replayed.Ref != first.Ref {
		t.Fatalf("replayed create changed the GUID: %+v, %v", replayed, err)
	}
	changed := constraints
	changed.VdevFailures = 2
	if err := CheckVMVolumeStoragePolicy(ctx, vmID, first.Ref, originalSize, changed); !errors.Is(err, ErrVMStoragePolicyMismatch) {
		t.Fatalf("existing volume accepted an incompatible policy: %v", err)
	}
	if err := CheckVMVolumeStoragePolicy(ctx, vmID, first.Ref, originalSize, constraints); err != nil {
		t.Fatalf("compatible policy on existing volume: %v", err)
	}
	if _, err := CreateVMVolumeForPolicy(ctx, vmID, poolGUID, originalSize, changed); !errors.Is(err, ErrVMStoragePolicyMismatch) {
		t.Fatalf("replayed volume under an incompatible policy: %v", err)
	}
	if preserved, err := ReadVMVolume(ctx, vmID, first.Ref); err != nil || preserved.Ref != first.Ref {
		t.Fatalf("the refused policy replay removed an existing volume: %+v, %v", preserved, err)
	}
	wrong := first.Ref
	wrong.VolumeGUID = "1"
	if first.Ref.VolumeGUID == wrong.VolumeGUID {
		wrong.VolumeGUID = "2"
	}
	if _, err := GrowVMVolume(ctx, vmID, wrong, originalSize, grownSize); !errors.Is(err, ErrVMVolumeChanged) {
		t.Fatalf("wrong volume GUID allowed a grow: %v", err)
	}
	changed = constraints
	changed.MinimumFreeGiB = 1
	if _, err := GrowVMVolumeForPolicy(ctx, vmID, first.Ref, originalSize, grownSize, changed); !errors.Is(err, ErrVMVolumeCapacity) {
		t.Fatalf("grow accepted less than 1 GiB of required headroom: %v", err)
	}
	if got := run("zfs", "get", "-Hp", "-o", "value", "refreservation", dataset); got != reserved {
		t.Fatalf("rejected grow changed the reservation: %q, originally %q", got, reserved)
	}
	target, err := findVMVolumeTarget(ctx, poolGUID, vmID)
	if err != nil {
		t.Fatal(err)
	}
	if err := target.reservePolicyGrowth(ctx, first, grownSize, constraints); err != nil {
		t.Fatalf("reserve growth before simulating an interrupted request: %v", err)
	}
	if still, err := ReadVMVolume(ctx, vmID, first.Ref); err != nil || still.SizeBytes != originalSize {
		t.Fatalf("the reservation itself changed the visible size: %+v, %v", still, err)
	}
	for range 2 {
		grown, err := GrowVMVolumeForPolicy(ctx, vmID, first.Ref, originalSize, grownSize, constraints)
		if err != nil || grown.Ref != first.Ref || grown.SizeBytes != grownSize {
			t.Fatalf("grow or replay failed: %+v, %v", grown, err)
		}
	}
	file, err = OpenVMVolumeDevice(ctx, vmID, first.Ref, grownSize)
	if err != nil {
		t.Fatal(err)
	}
	stored := make([]byte, len(data))
	_, readErr := file.ReadAt(stored, 4096)
	file.Close()
	if readErr != nil || !bytes.Equal(stored, data) {
		t.Fatalf("native resize did not preserve written data: %q, %v", stored, readErr)
	}
	snapshot := first.Dataset + "@keep"
	run("zfs", "snapshot", snapshot)
	if err := CheckVMVolumeDeletion(ctx, vmID, first.Ref, grownSize); !errors.Is(err, ErrVMVolumeDependents) {
		t.Fatalf("dry run accepted a volume with a snapshot: %v", err)
	}
	if err := DestroyVMVolume(ctx, vmID, first.Ref); !errors.Is(err, ErrZFSUnconfirmed) {
		t.Fatalf("a volume with a snapshot was not protected: %v", err)
	}
	run("zfs", "destroy", snapshot)
	if err := CheckVMVolumeDeletion(ctx, vmID, first.Ref, grownSize); err != nil {
		t.Fatalf("dry run rejected the exact volume without snapshots: %v", err)
	}
	for range 2 {
		if err := DestroyVMVolume(ctx, vmID, first.Ref); err != nil {
			t.Fatalf("destroy or replay failed: %v", err)
		}
	}
	newVolume, err := CreateVMVolume(ctx, vmID, poolGUID, originalSize)
	if err != nil || newVolume.Ref == first.Ref {
		t.Fatalf("replacement has invalid identity: %+v, %v", newVolume, err)
	}
	if err := DestroyVMVolume(ctx, vmID, first.Ref); !errors.Is(err, ErrVMVolumeChanged) {
		t.Fatalf("stale GUID allowed deletion of a replacement volume: %v", err)
	}
	hold, err := OpenVMVolumeDevice(ctx, vmID, newVolume.Ref, originalSize)
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Close()
	_, err = runZFSQuery(ctx, 5*time.Second, target.tool, "destroy", newVolume.Dataset)
	var failure *exec.ExitError
	if !errors.As(err, &failure) || !strings.Contains(string(failure.Stderr), "dataset is busy") {
		t.Fatalf("the open volume did not reproduce the transient busy error: %v", err)
	}
	released := make(chan error, 1)
	const releaseDelay = 800 * time.Millisecond
	start := time.Now()
	timer := time.AfterFunc(releaseDelay, func() { released <- hold.Close() })
	defer timer.Stop()
	if err := DestroyVMVolume(ctx, vmID, newVolume.Ref); err != nil {
		t.Fatalf("destroy after releasing the open volume: %v", err)
	}
	if time.Since(start) < releaseDelay {
		t.Fatal("destroy reported success before the block device closed")
	}
	if err := <-released; err != nil {
		t.Fatal(err)
	}
}
