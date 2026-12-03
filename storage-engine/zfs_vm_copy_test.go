package storage

import (
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeZFSVolumeCopy(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_ZFS") != "1" {
		t.Skip("requires OpenZFS on a disposable Linux host")
	}
	ctx := t.Context()
	run := func(tool string, args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, tool, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %s: %v: %s", tool, args[0], err, out)
		}
		return strings.TrimSpace(string(out))
	}
	base := t.TempDir()
	suffix := strings.ToLower(rand.Text()[:8])
	sourceName, targetName := "bbh-copy-src-"+suffix, "bbh-copy-dst-"+suffix
	newPool := func(name, diskPrefix string) string {
		t.Helper()
		disks := []string{filepath.Join(base, diskPrefix+"-a"), filepath.Join(base, diskPrefix+"-b")}
		for _, path := range disks {
			if err := os.WriteFile(path, nil, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Truncate(path, 256<<20); err != nil {
				t.Fatal(err)
			}
		}
		run("zpool", "create", "-o", "cachefile=none", "-m", "none", name, "mirror", disks[0], disks[1])
		t.Cleanup(func() {
			if out, err := exec.Command("zpool", "destroy", name).CombinedOutput(); err != nil {
				t.Errorf("remove private test pool %s: %v: %s", name, err, out)
			}
		})
		return run("zpool", "get", "-Hp", "-o", "value", "guid", name)
	}
	sourceGUID, targetGUID := newPool(sourceName, "src"), newPool(targetName, "dst")
	if placement := observeZFSVMPlacement(ctx, []string{targetName})[targetName]; placement == nil || placement.VdevFailures != 1 {
		t.Fatalf("destination mirror was not recognized: %+v\n%s", placement, run("zpool", "status", "-LPp", targetName))
	}
	const vm = "dd72d548-a130-4016-a951-3ccd8e3f6ad3"
	const operation = "7e50c38f-3ef0-400e-8e37-75b4f58841f3"
	const other = "20c9c91d-9662-494a-a284-b639649823e7"
	const size = 16 << 20
	source, err := CreateVMVolume(ctx, vm, sourceGUID, size)
	if err != nil {
		t.Fatal(err)
	}
	writeVolume := func(vm string, ref VMVolumeRef, contents string) {
		t.Helper()
		disk, err := OpenVMVolumeDevice(ctx, vm, ref, size)
		if err != nil {
			t.Fatal(err)
		}
		_, writeErr := disk.WriteAt([]byte(contents), 4096)
		if err := errors.Join(writeErr, disk.Sync(), disk.Close()); err != nil {
			t.Fatal(err)
		}
	}
	writeSource := func(contents string) { writeVolume(vm, source.Ref, contents) }
	writeSource("before checkpoint")
	run("zfs", "snapshot", source.Dataset+"@checkpoint")
	writeSource("after checkpoint ")
	rules := VMStorageRequirements{VMStorageConstraints: VMStorageConstraints{Media: VMStorageAny, VdevFailures: 1}}
	blocked := rules
	blocked.VdevFailures = 2
	if _, err := CopyVMVolume(ctx, vm, operation, source.Ref, targetGUID, size, blocked); !errors.Is(err, ErrVMStoragePolicyMismatch) {
		t.Fatalf("destination without the required redundancy was accepted: %v", err)
	}
	blocked = rules
	blocked.MinimumFreeGiB = 1
	if _, err := CopyVMVolume(ctx, vm, operation, source.Ref, targetGUID, size, blocked); !errors.Is(err, ErrVMVolumeCapacity) {
		t.Fatalf("destination without the required capacity was accepted: %v", err)
	}
	if got := run("zfs", "list", "-Hp", "-d", "1", "-t", "snapshot", "-o", "name", source.Dataset); got != source.Dataset+"@checkpoint" {
		t.Fatalf("a rejected destination mutated the original snapshots: %s", got)
	}
	target, err := CopyVMVolume(ctx, vm, operation, source.Ref, targetGUID, size, rules)
	if err != nil {
		t.Fatal(err)
	}
	if target.Ref.PoolGUID != targetGUID || target.SizeBytes != size || target.Dataset != targetName+"/bbhyper-vm-"+vm {
		t.Fatalf("copy has the wrong identity: %+v", target)
	}
	if got := run("zfs", "get", "-Hp", "-o", "value", "guid", target.Dataset+"@checkpoint"); got !=
		run("zfs", "get", "-Hp", "-o", "value", "guid", source.Dataset+"@checkpoint") {
		t.Fatalf("the copied user snapshot does not match the source: %s", got)
	}
	if again, err := CopyVMVolume(ctx, vm, operation, source.Ref, targetGUID, size, rules); err != nil || again.Ref != target.Ref {
		t.Fatalf("replayed copy did not preserve the target identity: %+v, %v", again, err)
	}
	if _, err := CopyVMVolume(ctx, vm, other, source.Ref, targetGUID, size, rules); !errors.Is(err, ErrVMVolumeChanged) {
		t.Fatalf("a different operation reused an occupied destination: %v", err)
	}
	writeSource("changed source   ")
	if staged, err := StageVMVolumeHistory(ctx, vm, operation, source.Ref, targetGUID, size, rules); err != nil ||
		staged.Ref != target.Ref || staged.CheckpointGUID != target.CheckpointGUID {
		t.Fatalf("checkpoint staging did not preserve the replica while the source head changed: %+v, %v", staged, err)
	}
	if _, err := CopyVMVolume(ctx, vm, operation, source.Ref, targetGUID, size, rules); !errors.Is(err, ErrVMVolumeCopyVerification) {
		t.Fatalf("copy was accepted after the source changed: %v", err)
	}
	if original, err := ReadVMVolume(ctx, vm, source.Ref); err != nil || original.Ref != source.Ref {
		t.Fatalf("the original disk disappeared: %+v, %v", original, err)
	}

	t.Run("release-sealed-source", func(t *testing.T) {
		writeVolume(vm, target.Ref, "changed source   ")
		if err := verifyVMVolumeCopy(ctx, vm, source.Ref, target.Ref, size); err != nil {
			t.Fatal(err)
		}
		seal, err := SealVMVolumeForLiveMove(ctx, vm, operation, source.Ref, target.Ref, target.CheckpointGUID)
		if err != nil {
			t.Fatal(err)
		}
		if again, err := SealVMVolumeForLiveMove(ctx, vm, operation, source.Ref, target.Ref, target.CheckpointGUID); err != nil || again != seal {
			t.Fatalf("a repeated cutover changed its seal: %s, %v", again, err)
		}
		if got := run("zfs", "get", "-Hp", "-o", "value", "guid", source.Dataset+"@"+liveMoveSealTag(operation)); got != seal {
			t.Fatalf("source seal GUID = %s, want %s", got, seal)
		}
		if err := ReleaseLiveCopiedVMVolume(ctx, vm, operation, source.Ref, target.Ref, target.CheckpointGUID, "1"); !errors.Is(err, ErrVMVolumeCopyVerification) {
			t.Fatalf("a different seal permitted retirement: %v", err)
		}
		for range 2 {
			if err := ReleaseLiveCopiedVMVolume(ctx, vm, operation, source.Ref, target.Ref, target.CheckpointGUID, seal); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := ReadVMVolume(ctx, vm, source.Ref); !errors.Is(err, ErrVMVolumeNotFound) {
			t.Fatalf("sealed source was not removed: %v", err)
		}
		if got := run("zfs", "list", "-Hp", "-d", "1", "-t", "snapshot", "-o", "name", target.Dataset); got != target.Dataset+"@checkpoint" {
			t.Fatalf("retirement did not preserve the user's snapshot: %s", got)
		}
	})

	t.Run("keep-source-after-write", func(t *testing.T) {
		const vm = "1bb7fc99-bfe1-4de6-87cf-8c050844ce7e"
		original, err := CreateVMVolume(ctx, vm, sourceGUID, size)
		if err != nil {
			t.Fatal(err)
		}
		copied, err := StageVMVolumeHistory(ctx, vm, other, original.Ref, targetGUID, size, rules)
		if err != nil {
			t.Fatal(err)
		}
		seal, err := SealVMVolumeForLiveMove(ctx, vm, other, original.Ref, copied.Ref, copied.CheckpointGUID)
		if err != nil {
			t.Fatal(err)
		}
		writeVolume(vm, original.Ref, "written after cutover")
		run("zpool", "sync", sourceName)
		if err := ReleaseLiveCopiedVMVolume(ctx, vm, other, original.Ref, copied.Ref, copied.CheckpointGUID, seal); !errors.Is(err, ErrVMVolumeCopyVerification) {
			t.Fatalf("retirement permitted a source that changed after cutover: %v", err)
		}
		if current, err := ReadVMVolume(ctx, vm, original.Ref); err != nil || current.ReadOnly {
			t.Fatalf("a refused retirement changed the source: %+v, %v", current, err)
		}
		if err := DiscardStagedVMVolume(ctx, vm, other, original.Ref, targetGUID, copied.Ref.VolumeGUID); !errors.Is(err, ErrVMVolumeChanged) {
			t.Fatalf("normal cancellation was allowed after sealing: %v", err)
		}
		if err := DiscardStoppedLiveMove(ctx, vm, other, original.Ref, copied.Ref, "1"); !errors.Is(err, ErrVMVolumeChanged) {
			t.Fatalf("stopped guest cleanup accepted a different seal: %v", err)
		}
		for range 2 {
			if err := DiscardStoppedLiveMove(ctx, vm, other, original.Ref, copied.Ref, seal); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := ReadVMVolume(ctx, vm, copied.Ref); !errors.Is(err, ErrVMVolumeNotFound) {
			t.Fatalf("the staged replica still exists after rollback: %v", err)
		}
		if current, err := ReadVMVolume(ctx, vm, original.Ref); err != nil || current.ReadOnly {
			t.Fatalf("stopped guest cleanup changed the source: %+v, %v", current, err)
		}
	})

	t.Run("discard-staged-copy", func(t *testing.T) {
		const vm = "ce05cc43-b35d-4446-bc75-f2c755cfd864"
		original, err := CreateVMVolume(ctx, vm, sourceGUID, size)
		if err != nil {
			t.Fatal(err)
		}
		const contents = "guest-write-after-staging"
		run("zfs", "snapshot", original.Dataset+"@user-snapshot")
		run("zfs", "hold", "user-hold", original.Dataset+"@user-snapshot")
		copied, err := StageVMVolumeHistory(ctx, vm, operation, original.Ref, targetGUID, size, rules)
		if err != nil {
			t.Fatal(err)
		}
		writeVolume(vm, original.Ref, contents)
		if err := DiscardStagedVMVolume(ctx, vm, other, original.Ref, targetGUID, copied.Ref.VolumeGUID); !errors.Is(err, ErrVMVolumeChanged) {
			t.Fatalf("a different operation was allowed to discard the replica: %v", err)
		}
		if err := DiscardStagedVMVolume(ctx, vm, operation, original.Ref, targetGUID, original.Ref.VolumeGUID); !errors.Is(err, ErrVMVolumeChanged) {
			t.Fatalf("a different volume GUID was allowed to discard the replica: %v", err)
		}
		run("zfs", "hold", "destination-only", copied.Dataset+"@user-snapshot")
		if err := DiscardStagedVMVolume(ctx, vm, operation, original.Ref, targetGUID, copied.Ref.VolumeGUID); !errors.Is(err, ErrVMVolumeDependents) {
			t.Fatalf("a hold unique to the destination did not block deletion: %v", err)
		}
		run("zfs", "release", "destination-only", copied.Dataset+"@user-snapshot")
		for range 2 {
			if err := DiscardStagedVMVolume(ctx, vm, operation, original.Ref, targetGUID, copied.Ref.VolumeGUID); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := ReadVMVolume(ctx, vm, copied.Ref); !errors.Is(err, ErrVMVolumeNotFound) {
			t.Fatalf("the staged replica still exists: %v", err)
		}
		if got := run("zfs", "list", "-Hp", "-d", "1", "-t", "snapshot", "-o", "name", original.Dataset); got != original.Dataset+"@user-snapshot" {
			t.Fatalf("discard changed the user's source snapshot: %s", got)
		}
		if holds := run("zfs", "holds", "-H", original.Dataset+"@user-snapshot"); !strings.Contains(holds, "\tuser-hold\t") {
			t.Fatalf("discard removed the hold from the source snapshot: %s", holds)
		}
		disk, err := OpenVMVolumeForRead(ctx, vm, original.Ref, size)
		if err != nil {
			t.Fatal(err)
		}
		defer disk.Close()
		actual := make([]byte, len(contents))
		if _, err := disk.ReadAt(actual, 4096); err != nil || string(actual) != contents {
			t.Fatalf("source write after staging = %q, %v", actual, err)
		}
	})
}
