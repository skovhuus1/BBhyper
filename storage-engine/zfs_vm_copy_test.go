//go:build linux && (amd64 || arm64)

package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeZFSVolumeCopy(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_ZFS") != "1" {
		t.Skip("requires OpenZFS on a disposable Linux host")
	}
	ctx := t.Context()
	run := func(t *testing.T, tool string, args ...string) string {
		t.Helper()
		cmdCtx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
		defer cancel()
		cmd := exec.CommandContext(cmdCtx, tool, args...)
		cmd.WaitDelay = 2 * time.Second
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %s: %v: %s", tool, args[0], errors.Join(err, cmdCtx.Err()), out)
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
		run(t, "zpool", "create", "-o", "cachefile=none", "-m", "none", name, "mirror", disks[0], disks[1])
		t.Cleanup(func() {
			// Cleanup runs after the test context is canceled.
			cleanup, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(cleanup, "zpool", "destroy", name)
			cmd.WaitDelay = 2 * time.Second
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("remove private test pool %s: %v: %s", name, err, out)
			}
		})
		return run(t, "zpool", "get", "-Hp", "-o", "value", "guid", name)
	}
	sourceGUID, targetGUID := newPool(sourceName, "src"), newPool(targetName, "dst")
	if placement := observeZFSVMPlacement(ctx, []string{targetName})[targetName]; placement == nil || placement.VdevFailures != 1 {
		t.Fatalf("destination mirror was not recognized: %+v\n%s", placement, run(t, "zpool", "status", "-LPp", targetName))
	}
	const vm = "dd72d548-a130-4016-a951-3ccd8e3f6ad3"
	const operation = "7e50c38f-3ef0-400e-8e37-75b4f58841f3"
	const other = "20c9c91d-9662-494a-a284-b639649823e7"
	const size = 16 << 20
	source, err := CreateVMVolume(ctx, vm, sourceGUID, size)
	if err != nil {
		t.Fatal(err)
	}
	writeVolume := func(t *testing.T, vm string, ref VMVolumeRef, contents string) {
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
	writeSource := func(contents string) { writeVolume(t, vm, source.Ref, contents) }
	writeSource("before checkpoint")
	run(t, "zfs", "snapshot", source.Dataset+"@checkpoint")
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
	if got := run(t, "zfs", "list", "-Hp", "-d", "1", "-t", "snapshot", "-o", "name", source.Dataset); got != source.Dataset+"@checkpoint" {
		t.Fatalf("a rejected destination mutated the original snapshots: %s", got)
	}
	target, err := CopyVMVolume(ctx, vm, operation, source.Ref, targetGUID, size, rules)
	if err != nil {
		t.Fatal(err)
	}
	if target.Ref.PoolGUID != targetGUID || target.SizeBytes != size || target.Dataset != targetName+"/bbhyper-vm-"+vm {
		t.Fatalf("copy has the wrong identity: %+v", target)
	}
	if got := run(t, "zfs", "get", "-Hp", "-o", "value", "guid", target.Dataset+"@checkpoint"); got !=
		run(t, "zfs", "get", "-Hp", "-o", "value", "guid", source.Dataset+"@checkpoint") {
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
		writeVolume(t, vm, target.Ref, "changed source   ")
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
		if got := run(t, "zfs", "get", "-Hp", "-o", "value", "guid", source.Dataset+"@"+liveMoveSealTag(operation)); got != seal {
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
		if got := run(t, "zfs", "list", "-Hp", "-d", "1", "-t", "snapshot", "-o", "name", target.Dataset); got != target.Dataset+"@checkpoint" {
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
		writeVolume(t, vm, original.Ref, "written after cutover")
		run(t, "zpool", "sync", sourceName)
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
		run(t, "zfs", "snapshot", original.Dataset+"@user-snapshot")
		run(t, "zfs", "hold", "user-hold", original.Dataset+"@user-snapshot")
		copied, err := StageVMVolumeHistory(ctx, vm, operation, original.Ref, targetGUID, size, rules)
		if err != nil {
			t.Fatal(err)
		}
		writeVolume(t, vm, original.Ref, contents)
		if err := DiscardStagedVMVolume(ctx, vm, other, original.Ref, targetGUID, copied.Ref.VolumeGUID); !errors.Is(err, ErrVMVolumeChanged) {
			t.Fatalf("a different operation was allowed to discard the replica: %v", err)
		}
		if err := DiscardStagedVMVolume(ctx, vm, operation, original.Ref, targetGUID, original.Ref.VolumeGUID); !errors.Is(err, ErrVMVolumeChanged) {
			t.Fatalf("a different volume GUID was allowed to discard the replica: %v", err)
		}
		run(t, "zfs", "hold", "destination-only", copied.Dataset+"@user-snapshot")
		if err := DiscardStagedVMVolume(ctx, vm, operation, original.Ref, targetGUID, copied.Ref.VolumeGUID); !errors.Is(err, ErrVMVolumeDependents) {
			t.Fatalf("a hold unique to the destination did not block deletion: %v", err)
		}
		run(t, "zfs", "release", "destination-only", copied.Dataset+"@user-snapshot")
		for range 2 {
			if err := DiscardStagedVMVolume(ctx, vm, operation, original.Ref, targetGUID, copied.Ref.VolumeGUID); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := ReadVMVolume(ctx, vm, copied.Ref); !errors.Is(err, ErrVMVolumeNotFound) {
			t.Fatalf("the staged replica still exists: %v", err)
		}
		if got := run(t, "zfs", "list", "-Hp", "-d", "1", "-t", "snapshot", "-o", "name", original.Dataset); got != original.Dataset+"@user-snapshot" {
			t.Fatalf("discard changed the user's source snapshot: %s", got)
		}
		if holds := run(t, "zfs", "holds", "-H", original.Dataset+"@user-snapshot"); !strings.Contains(holds, "\tuser-hold\t") {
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

	t.Run("replicate-locally", func(t *testing.T) {
		const vm = "309ff5c9-e169-45ba-a323-44f13690c935"
		const replicaID = "778d427c-e2b1-4f69-8c6f-6ef8d45dbb86"
		const staleOperation = "0a9c5e87-bf96-478d-bf5f-08fb684bc7e8"
		const replicaSize = 1 << 30
		sourceDataset := sourceName + "/bbhyper-vm-" + vm
		run(t, "zfs", "create", "-s", "-V", "1G", "-b", "16K", "-o", "volmode=dev", "-o", vmVolumeOwner+"="+vm, sourceDataset)
		sourceRef := VMVolumeRef{PoolGUID: sourceGUID, VolumeGUID: run(t, "zfs", "get", "-Hp", "-o", "value", "guid", sourceDataset)}
		original, err := ReadVMVolume(ctx, vm, sourceRef)
		if err != nil {
			t.Fatal(err)
		}
		write := func(offset int64, data []byte) {
			t.Helper()
			disk, err := OpenVMVolumeDevice(ctx, vm, original.Ref, replicaSize)
			if err != nil {
				t.Fatal(err)
			}
			_, writeErr := disk.WriteAt(data, offset)
			if err := errors.Join(writeErr, disk.Sync(), disk.Close()); err != nil {
				t.Fatal(err)
			}
		}
		contents := make([]byte, 2<<20)
		if _, err := rand.Read(contents); err != nil {
			t.Fatal(err)
		}
		write(0, contents)
		first := LocalVMReplication{VMID: vm, ReplicaID: replicaID, OperationID: operation,
			Source: original.Ref, DestinationPoolGUID: targetGUID}
		firstSnapshot, err := PrepareLocalVMReplication(ctx, first)
		if err != nil {
			t.Fatal(err)
		}
		changed := bytes.Repeat([]byte{27}, 16<<10)
		write(4096, changed)
		var firstPoint LocalVMReplicaPoint
		if cli := os.Getenv("BBHYPER_TEST_REPLICATION_CLI"); cli != "" {
			definition := "/etc/bbhyper/vms/" + vm + ".json"
			file, err := os.OpenFile(definition, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Remove(definition) })
			_, err = fmt.Fprintf(file, `{"version":2,"id":%q,"name":"Local replica fixture","vcpus":1,"memoryMiB":384,"diskGiB":1,"zfsVolume":{"poolGuid":%q,"volumeGuid":%q}}`,
				vm, sourceGUID, original.Ref.VolumeGUID)
			if err := errors.Join(err, file.Close()); err != nil {
				t.Fatal(err)
			}
			type cliResult struct {
				output []byte
				err    error
			}
			results := make(chan cliResult, 2)
			for range 2 {
				go func() {
					output, err := exec.CommandContext(ctx, cli, "replicate-local-system-disk", "--vm", vm, "--replica", replicaID,
						"--operation", operation, "--destination-pool", targetGUID).CombinedOutput()
					results <- cliResult{output, err}
				}()
			}
			var reused LocalVMReplicaPoint
			for range 2 {
				result := <-results
				if result.err != nil {
					t.Fatalf("replicate through the host CLI: %v: %s", result.err, result.output)
				}
				var receipt LocalVMReplicaPoint
				if err := json.Unmarshal(result.output, &receipt); err != nil {
					t.Fatal(err)
				}
				if receipt.Reused {
					reused = receipt
				} else {
					firstPoint = receipt
				}
			}
			if firstPoint.VolumeGUID == "" || reused.VMReplicationBase != firstPoint.VMReplicationBase || reused.StreamBytes != 0 {
				t.Fatalf("concurrent CLI requests did not share one verified replication: %+v %+v", firstPoint, reused)
			}
		} else {
			firstPoint, err = TransferLocalVMReplication(ctx, first, firstSnapshot)
			if err != nil {
				t.Fatal(err)
			}
		}
		if firstPoint.Incremental || firstPoint.Reused || firstPoint.SnapshotGUID != firstSnapshot ||
			firstPoint.StreamBytes < uint64(len(contents)) {
			t.Fatalf("unexpected full replication receipt: %+v", firstPoint)
		}
		// Do not change readonly on a zvol after creation. Some OpenZFS
		// kernels dereference a missing disk in zvol_os_set_disk_ro, even
		// with volmode=none. Inherit readonly from a filesystem that has
		// no volumes yet and never toggle the property on the child.
		parent := targetName + "/verify"
		run(t, "zfs", "create", "-o", "mountpoint=none", "-o", "readonly=on", parent)
		verifySnapshot := func(point LocalVMReplicaPoint, cloneVM string, expected []byte) {
			t.Helper()
			destination := targetName + "/bbhyper-replica-" + replicaID
			snapshot := destination + "@" + first.snapshotTag(point.OperationID)
			clone := parent + "/bbhyper-vm-" + cloneVM
			run(t, "zfs", "clone", "-o", "volmode=dev", "-o", vmVolumeOwner+"="+cloneVM, snapshot, clone)
			guid := run(t, "zfs", "get", "-Hp", "-o", "value", "guid", clone)
			target, err := findVMVolumeTarget(ctx, targetGUID, cloneVM)
			if err != nil {
				t.Fatal(err)
			}
			target.name = clone
			disk, err := openVerifiedVMVolumeDevice(ctx, replicaSize, false, func() (VMVolume, error) {
				volume, err := target.read(ctx, guid)
				if err == nil && !volume.ReadOnly {
					return VMVolume{}, ErrVMVolumeChanged
				}
				return volume, err
			})
			if err != nil {
				t.Fatal(err)
			}
			actual := make([]byte, len(expected))
			_, readErr := disk.ReadAt(actual, 0)
			if err := errors.Join(readErr, disk.Close()); err != nil || !bytes.Equal(actual, expected) {
				t.Fatalf("replica contents for checkpoint %s differ: %v", point.OperationID, err)
			}
		}
		verifySnapshot(firstPoint, "56932e41-cf79-42f3-935e-4efb73b08113", contents)

		second := first
		second.OperationID = other
		second.Base = &firstPoint.VMReplicationBase
		secondSnapshot, err := PrepareLocalVMReplication(ctx, second)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := TransferLocalVMReplication(ctx, second, firstSnapshot); !errors.Is(err, ErrVMReplicaChanged) {
			t.Fatalf("wrong prepared checkpoint was accepted: %v", err)
		}
		if again, err := PrepareLocalVMReplication(ctx, second); err != nil || again != secondSnapshot {
			t.Fatalf("retry changed the prepared checkpoint: %s %v", again, err)
		}
		secondPoint, err := TransferLocalVMReplication(ctx, second, secondSnapshot)
		if err != nil {
			t.Fatal(err)
		}
		if !secondPoint.Incremental || secondPoint.Reused || secondPoint.VolumeGUID != firstPoint.VolumeGUID ||
			secondPoint.StreamBytes == 0 || secondPoint.StreamBytes >= firstPoint.StreamBytes/4 {
			t.Fatalf("expected a smaller incremental transfer on the same replica: full=%+v delta=%+v", firstPoint, secondPoint)
		}
		if replay, err := TransferLocalVMReplication(ctx, second, secondSnapshot); err != nil || !replay.Reused ||
			replay.SnapshotGUID != secondSnapshot || replay.StreamBytes != 0 {
			t.Fatalf("replayed replication did not reuse the completed snapshot: %+v %v", replay, err)
		}
		stale := second
		stale.OperationID = staleOperation
		if _, err := PrepareLocalVMReplication(ctx, stale); !errors.Is(err, ErrVMReplicationBase) {
			t.Fatalf("an earlier base was accepted after the destination progressed: %v", err)
		}
		if snapshots := run(t, "zfs", "list", "-Hp", "-d", "1", "-t", "snapshot", "-o", "name", original.Dataset); strings.Contains(snapshots, staleOperation) {
			t.Fatal("declining a stale base left a source snapshot")
		}
		expected := bytes.Clone(contents)
		copy(expected[4096:], changed)
		verifySnapshot(secondPoint, "d9093df8-ef62-4773-8158-dd436420d1df", expected)
		t.Logf("BBHYPER_LOCAL_ZFS_REPLICA verified two generations and reduced the native stream from %d to %d bytes", firstPoint.StreamBytes, secondPoint.StreamBytes)
	})
}
