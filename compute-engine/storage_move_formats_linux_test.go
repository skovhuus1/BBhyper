//go:build linux

package compute

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"virtualization-platform/backup-engine"
	"virtualization-platform/storage-engine"
)

func TestNativeSystemDiskMovesBetweenFormats(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_ZFS_VM") != "1" || os.Geteuid() != 0 {
		t.Skip("requires a disposable Linux node with OpenZFS, loop mounts, BBHyper units and QEMU")
	}
	ctx := t.Context()
	run := func(tool string, args ...string) string {
		t.Helper()
		output, err := exec.CommandContext(ctx, tool, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v: %s", tool, args, err, output)
		}
		return string(bytes.TrimSpace(output))
	}
	cleanup := func(tool string, args ...string) {
		t.Helper()
		if output, err := exec.Command(tool, args...).CombinedOutput(); err != nil {
			t.Errorf("%s %v: %v: %s", tool, args, err, output)
		}
	}
	if !VMFileStorageMoveReady() {
		t.Fatal("the installed VM disk and storage move units are required")
	}
	id := NewID()
	scratch := t.TempDir()
	pool := "bbh-formats-" + id[:8]
	poolDisk := filepath.Join(scratch, "pool")
	run("truncate", "-s", "4G", poolDisk)
	run("zpool", "create", "-o", "cachefile=none", "-m", "none", pool, poolDisk)
	t.Cleanup(func() { cleanup("zpool", "destroy", pool) })
	guid := run("zpool", "get", "-Hp", "-o", "value", "guid", pool)

	mount := "/mnt/bbhyper-backup-volumes/test-" + id[:8]
	image := filepath.Join(scratch, "ext4")
	run("truncate", "-s", "3G", image)
	run("mkfs.ext4", "-F", image)
	if err := os.Mkdir(mount, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Remove(mount); err != nil {
			t.Error(err)
		}
	})
	run("mount", "-o", "loop", image, mount)
	t.Cleanup(func() { cleanup("umount", mount) })
	choices, err := backup.VMDataStoreChoices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	index := slices.IndexFunc(choices, func(store backup.LocalBackupStorage) bool {
		return store.Name == filepath.Base(mount)
	})
	if index < 0 {
		t.Fatalf("the mounted ext4 datastore was not offered: %+v", choices)
	}
	storeID := choices[index].ID

	const offset = 4 << 20
	payload := bytes.Repeat([]byte{0x19, 0x31, 0xba, 0x92}, (2<<20)/4)
	boot := buildDiskMirrorGuest(t)
	vol, err := storage.CreateVMVolume(ctx, id, guid, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	vm := Definition{Version: ZFSVolumeVersion, ID: id, Name: "Mixed format move", VCPUs: 1, MemoryMiB: 192, DiskGiB: 1, ZFSVolume: vol.Ref}
	unit := "bbhyper-vm@" + id + ".service"
	if err := Save(DefinitionsDir, vm); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup("systemctl", "stop", unit)
		_ = exec.Command("systemctl", "clean", "--what=state", unit).Run()
		if err := os.Remove(filepath.Join(DefinitionsDir, id+".json")); err != nil {
			t.Error(err)
		}
	})
	initial, err := storage.OpenVMVolumeDevice(ctx, id, vm.ZFSVolume, vm.SystemDiskBytes())
	if err != nil {
		t.Fatal(err)
	}
	_, bootErr := initial.WriteAt(boot, 0)
	_, payloadErr := initial.WriteAt(payload, offset)
	if err := errors.Join(bootErr, payloadErr, initial.Sync(), initial.Close()); err != nil {
		t.Fatal(err)
	}

	move := func(live bool, destination StorageMoveInput, beforeDispatch func(StorageMoveSpec, string), wantError string) {
		t.Helper()
		destination.OperationID, destination.Revision = NewID(), vm.Revision()
		spec := StorageMoveSpec{VMID: id, Live: live, StorageMoveInput: destination}
		t.Logf("move to datastore %q or OpenZFS pool %q (live=%t, expected error=%q)",
			spec.DestinationStorageID, spec.DestinationPoolGUID, live, wantError)
		job := storageMoveJobUnit + spec.OperationID + ".service"
		jobDir := filepath.Join(storageMoveJobs, spec.OperationID)
		t.Cleanup(func() {
			cleanup("systemctl", "stop", job)
			if err := os.RemoveAll(jobDir); err != nil {
				t.Error(err)
			}
		})
		if beforeDispatch != nil {
			beforeDispatch(spec, jobDir)
		}
		pending, err := DispatchVMStorageMove(ctx, spec.OperationID, spec)
		if err != nil || pending.State != "pending" {
			t.Fatalf("dispatch disk move %+v: %+v, %v", spec, pending, err)
		}
		deadline := time.Now().Add(time.Minute)
		for time.Now().Before(deadline) {
			status, err := DispatchVMStorageMove(ctx, spec.OperationID, spec)
			if err == nil && status.State == "pending" {
				time.Sleep(200 * time.Millisecond)
				continue
			}
			if err != nil || status.ErrorCode != wantError || !status.Valid(spec) {
				t.Log(run("journalctl", "--no-pager", "-u", job))
				t.Fatalf("finish disk move %+v: %+v, %v", spec, status, err)
			}
			current, err := Load(DefinitionsDir, id)
			if wantError != "" {
				if err != nil || current.Revision() != vm.Revision() {
					t.Fatalf("a refused format conversion changed the VM: %+v, %v", current, err)
				}
				return
			}
			if err != nil || status.State != "completed" || current.FileStorageMove != status.Move ||
				current.ZFSVolume.PoolGUID != spec.DestinationPoolGUID || current.SystemDiskStorageID != spec.DestinationStorageID {
				t.Fatalf("the saved disk placement did not change: %+v, %v", current, err)
			}
			if err := EnsureVMStorageMoveIdle(DefinitionsDir, id); err != nil {
				t.Fatalf("a completed move left the VM fenced: %v", err)
			}
			if again, err := DispatchVMStorageMove(ctx, spec.OperationID, spec); err != nil || again != status {
				t.Fatalf("retry changed the completed move: %+v, %v", again, err)
			}
			vm = current
			return
		}
		t.Log(run("journalctl", "--no-pager", "-u", job))
		t.Fatal("the storage move did not finish")
	}

	toExt4 := StorageMoveInput{DestinationStorageID: storeID}
	toZFS := StorageMoveInput{DestinationPoolGUID: guid, FileSource: true, Requirements: storage.VMStorageRequirements{
		VMStorageConstraints: storage.VMStorageConstraints{Media: storage.VMStorageAny},
	}}
	snapshot := pool + "/bbhyper-vm-" + id + "@before-conversion"
	run("zfs", "snapshot", snapshot)
	move(false, toExt4, nil, "vm_storage_move_format_snapshots")
	run("zfs", "destroy", snapshot)
	vm.StoragePolicy = StoragePolicyAssignment{ID: NewID(), Name: "ZFS placement", Revision: 1,
		Constraints: storage.VMStorageConstraints{Media: storage.VMStorageAny}}
	if err := CommitEdit(DefinitionsDir, vm); err != nil {
		t.Fatal(err)
	}
	move(false, toExt4, nil, "vm_storage_policy_mismatch")
	vm.StoragePolicy = StoragePolicyAssignment{}
	if err := CommitEdit(DefinitionsDir, vm); err != nil {
		t.Fatal(err)
	}
	move(false, toExt4, nil, "")
	qcow := filepath.Join(mount, storage.LocalVMSystemDirectory, mountedSystemDiskName(id))
	run("qemu-img", "snapshot", "-c", "before-conversion", qcow)
	move(false, toZFS, nil, "vm_storage_move_format_snapshots")
	run("qemu-img", "snapshot", "-d", "before-conversion", qcow)
	move(false, toZFS, nil, "")
	t.Log("start from the converted OpenZFS volume")
	if err := Start(ctx, id); err != nil {
		t.Log(run("journalctl", "--no-pager", "-u", unit))
		t.Fatal(err)
	}
	pid := run("systemctl", "show", "--property=MainPID", "--value", unit)
	guest := dialMirrorGuest(t, ctx, SerialSocketPath(id))
	defer guest.Close()
	write := func(value byte) {
		t.Helper()
		if err := guest.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := guest.Write([]byte{value}); err != nil {
			t.Fatal(err)
		}
		var reply [1]byte
		for {
			if _, err := io.ReadFull(guest, reply[:]); err != nil {
				t.Fatal(err)
			}
			if reply[0] != 'B' {
				break
			}
		}
		if reply[0] != value {
			t.Fatalf("guest acknowledged write %d, want %d", reply[0], value)
		}
	}
	prepare := func(spec StorageMoveSpec, jobDir string) localMoveJournal {
		t.Helper()
		if err := os.MkdirAll(jobDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := writePrivateJobRecord(jobDir, "request.json", spec); err != nil {
			t.Fatal(err)
		}
		_, transfer, err := prepareLocalMove(ctx, DefinitionsDir, spec)
		if err != nil {
			t.Fatal(err)
		}
		return transfer
	}
	// Advance through the normal transfer code to the durable state an
	// interrupted worker would leave. Let systemd start a new worker from it.
	atCutover := func(spec StorageMoveSpec, jobDir string, publish bool) {
		t.Helper()
		transfer := prepare(spec, jobDir)
		if err := transfer.provisionTarget(ctx, DefinitionsDir, vm, spec); err != nil {
			t.Fatal(err)
		}
		if err := runLocalMirror(ctx, jobDir, DefinitionsDir, vm, spec, transfer); err != nil {
			t.Fatal(err)
		}
		cutover, err := readLocalMove(DefinitionsDir, spec)
		if err != nil || !cutover.Switching {
			t.Fatalf("cutover was not recorded: %+v, %v", cutover, err)
		}
		if publish {
			if err := commitLocalMove(ctx, DefinitionsDir, vm, spec, cutover); err != nil {
				t.Fatal(err)
			}
			current, err := Load(DefinitionsDir, id)
			if err != nil || current.FileStorageMove != cutover.Receipt || current.FileStorageMove.SourceReleased {
				t.Fatalf("the new disk was not published with its source retained: %+v, %v", current, err)
			}
		}
		if power, err := PowerState(ctx, id); err != nil || power != "paused" {
			t.Fatalf("the VM is not fenced at cutover: %s, %v", power, err)
		}
		if err := EnsureVMStorageMoveIdle(DefinitionsDir, id); !errors.Is(err, ErrVMStorageMoveInProgress) {
			t.Fatalf("the unfinished cutover did not fence the definition: %v", err)
		}
		cancel := spec
		cancel.Cancel = true
		if _, err := DispatchVMStorageMove(ctx, spec.OperationID, cancel); !errors.Is(err, ErrLiveStorageMoveCommitted) {
			t.Fatalf("cancellation was allowed after cutover: %v", err)
		}
	}
	prepareCancellation := func(destination StorageMoveInput) (StorageMoveSpec, localMoveJournal) {
		t.Helper()
		destination.OperationID, destination.Revision = NewID(), vm.Revision()
		spec := StorageMoveSpec{VMID: id, Live: true, StorageMoveInput: destination}
		jobDir := filepath.Join(storageMoveJobs, spec.OperationID)
		t.Cleanup(func() {
			cleanup("systemctl", "stop", storageMoveJobUnit+spec.OperationID+".service")
			if err := os.RemoveAll(jobDir); err != nil {
				t.Error(err)
			}
		})
		transfer := prepare(spec, jobDir)
		spec.Cancel = true
		return spec, transfer
	}
	assertCancellation := func(spec StorageMoveSpec, wantState, wantError string) {
		t.Helper()
		deadline := time.Now().Add(25 * time.Second)
		for time.Now().Before(deadline) {
			status, err := DispatchVMStorageMove(ctx, spec.OperationID, spec)
			if err == nil && status.State == "pending" {
				time.Sleep(200 * time.Millisecond)
				continue
			}
			if err != nil || status.State != wantState || status.ErrorCode != wantError || !status.Valid(spec) {
				t.Log(run("journalctl", "--no-pager", "-u", storageMoveJobUnit+spec.OperationID+".service"))
				t.Fatalf("cancellation status: %+v, %v", status, err)
			}
			current, err := Load(DefinitionsDir, id)
			if err != nil || current.Revision() != vm.Revision() {
				t.Fatalf("cancellation changed the source assignment: %+v, %v", current, err)
			}
			return
		}
		t.Fatal("cancellation did not finish")
	}

	write(1)
	t.Log("cancel on the verified datastore before creating its private disk directory")
	if err := os.Remove(filepath.Dir(qcow)); err != nil {
		t.Fatal(err)
	}
	empty, _ := prepareCancellation(toExt4)
	assertCancellation(empty, "canceled", "")
	if err := EnsureVMStorageMoveIdle(DefinitionsDir, id); err != nil {
		t.Fatalf("cancellation before provisioning left the VM fenced: %v", err)
	}

	t.Log("cancel after allocating a QCOW2 copy, with its datastore temporarily unavailable")
	detached, provisional := prepareCancellation(toExt4)
	// The datastore can disappear after allocation but before the inode is journaled.
	if err := provisional.Target.provision(ctx, vm, detached.OperationID); err != nil {
		t.Fatal(err)
	}
	run("umount", mount)
	assertCancellation(detached, "paused", "vm_storage_move_unknown")
	if err := EnsureVMStorageMoveIdle(DefinitionsDir, id); !errors.Is(err, ErrVMStorageMoveInProgress) {
		t.Fatalf("cancellation lost the journal while the datastore was unavailable: %v", err)
	}
	write(2)
	run("mount", "-o", "loop", image, mount)
	detached.Generation++
	assertCancellation(detached, "canceled", "")
	if _, err := os.Stat(qcow); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("resumed cancellation left its provisional QCOW2 file: %v", err)
	}

	original := vm.ZFSVolume
	t.Log("resume after the new QCOW2 placement was saved and before the zvol was released")
	move(true, toExt4, func(spec StorageMoveSpec, jobDir string) { atCutover(spec, jobDir, true) }, "")
	if _, err := storage.ReadVMVolume(ctx, id, original); !errors.Is(err, storage.ErrVMVolumeNotFound) {
		t.Fatalf("the interrupted move still owns the original zvol: %v", err)
	}
	write(3)

	t.Log("cancel with a synchronized OpenZFS mirror before QEMU switches disks")
	ready, replica := prepareCancellation(toZFS)
	if err := replica.provisionTarget(ctx, DefinitionsDir, vm, ready); err != nil {
		t.Fatal(err)
	}
	socket := SocketPath(id)
	if err := replica.Mirror.startTransfer(ctx, socket, replica.Target.fileDriver(), true, 0, func() (*os.File, error) {
		return replica.openTarget(ctx, vm, ready.OperationID, true)
	}); err != nil {
		t.Fatal(err)
	}
	if err := replica.Mirror.waitTransferReady(ctx, socket); err != nil {
		t.Fatal(err)
	}
	write(4)
	assertCancellation(ready, "canceled", "")
	if _, err := storage.ReadVMVolume(ctx, id, replica.Target.Volume); !errors.Is(err, storage.ErrVMVolumeNotFound) {
		t.Fatalf("cancellation left its OpenZFS replica: %v", err)
	}
	write(5)

	t.Log("resume after the QEMU pivot and before the new OpenZFS placement was saved")
	move(true, toZFS, func(spec StorageMoveSpec, jobDir string) { atCutover(spec, jobDir, false) }, "")
	if _, err := os.Stat(qcow); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the interrupted move still owns the original QCOW2 file: %v", err)
	}
	write(6)
	if after := run("systemctl", "show", "--property=MainPID", "--value", unit); pid == "0" || after != pid {
		t.Fatalf("the live moves changed the guest process: %s to %s", pid, after)
	}
	if err := guest.Close(); err != nil {
		t.Fatal(err)
	}
	run("systemctl", "stop", unit)
	if err := Start(ctx, id); err != nil {
		t.Fatal(err)
	}
	guest = dialMirrorGuest(t, ctx, SerialSocketPath(id))
	defer guest.Close()
	write(7)
	run("systemctl", "stop", unit)
	t.Log("compare the last guest write and seeded data on the final volume")
	final, err := storage.OpenVMVolumeForRead(ctx, id, vm.ZFSVolume, vm.SystemDiskBytes())
	if err != nil {
		t.Fatal(err)
	}
	verifyMirrorDisk(t, final, 7, payload, offset)
	if err := final.Close(); err != nil {
		t.Fatal(err)
	}
}
