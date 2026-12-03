//go:build linux

package compute

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"virtualization-platform/backup-engine"
	"virtualization-platform/storage-engine"
)

func TestNativeZFSVMColdCopies(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_ZFS_VM") != "1" || os.Geteuid() != 0 {
		t.Skip("requires a disposable Linux node with OpenZFS, BBHyper units and QEMU")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	run := func(tool string, arguments ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, tool, arguments...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %s: %v: %s", tool, arguments[0], err, out)
		}
		return strings.TrimSpace(string(out))
	}
	base := t.TempDir()
	id := NewID()
	pool := "bbh-vm-test-" + id[:8]
	destination := "bbh-vm-dst-" + id[:8]
	poolWithDisks := func(name, prefix string) string {
		t.Helper()
		left, right := filepath.Join(base, prefix+"-a"), filepath.Join(base, prefix+"-b")
		run("truncate", "-s", "4G", left, right)
		run("zpool", "create", "-o", "cachefile=none", "-m", "none", name, "mirror", left, right)
		t.Cleanup(func() {
			if out, err := exec.Command("zpool", "destroy", name).CombinedOutput(); err != nil {
				t.Errorf("remove the disposable mirror: %v: %s", err, out)
			}
		})
		return run("zpool", "get", "-Hp", "-o", "value", "guid", name)
	}
	guid, destinationGUID := poolWithDisks(pool, "src"), poolWithDisks(destination, "dst")
	pools := storage.WithVMVolumeCapacity(ctx, storage.ObserveZFS(ctx))
	advertised := false
	for _, current := range pools.Pools {
		if current.GUID == guid && current.VMVolumeAvailableBytes != nil && *current.VMVolumeAvailableBytes >= 1<<30 {
			advertised = true
			break
		}
	}
	if !advertised {
		t.Fatalf("the writable mirror did not advertise VM disk capacity: %+v", pools)
	}
	vol, err := storage.CreateVMVolume(ctx, id, guid, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	vm := Definition{Version: ZFSVolumeVersion, ID: id, Name: "OpenZFS cold copy", VCPUs: 1, MemoryMiB: 192, DiskGiB: 1, ZFSVolume: vol.Ref}
	vm.StoragePolicy = StoragePolicyAssignment{ID: NewID(), Revision: 1, Name: "Mirror with headroom",
		Constraints: storage.VMStorageConstraints{Media: storage.VMStorageAny, VdevFailures: 1, MinimumFreeGiB: 1}}
	if err := Save(DefinitionsDir, vm); err != nil {
		t.Fatal(err)
	}
	unit := "bbhyper-vm@" + id + ".service"
	t.Cleanup(func() {
		_ = exec.Command("systemctl", "stop", unit).Run()
		_ = exec.Command("systemctl", "clean", "--what=state", unit).Run()
		if err := os.Remove(filepath.Join(DefinitionsDir, id+".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Errorf("remove disposable VM definition: %v", err)
		}
	})
	boot := filepath.Join(base, "boot.raw")
	buildGuestBoot(t, boot)
	code, err := os.ReadFile(boot)
	if err != nil {
		t.Fatal(err)
	}
	device, err := storage.OpenVMVolumeDevice(ctx, id, vol.Ref, vm.SystemDiskBytes())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := device.WriteAt(code, 0); err != nil {
		device.Close()
		t.Fatal(err)
	}
	if err := device.Close(); err != nil {
		t.Fatal(err)
	}
	if err := Start(ctx, id); err != nil {
		t.Log(run("journalctl", "--no-pager", "-u", unit, "-u", "bbhyper-vm-disk.socket", "-u", "bbhyper-vm-disk@*.service"))
		t.Fatal(err)
	}
	awaitGuestSerial(t, ctx, SerialSocketPath(id))
	if err := WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		if err := ResizeSystemDisk(ctx, vm, 3); !errors.Is(err, storage.ErrVMVolumeCapacity) {
			t.Fatalf("online growth consumed the required headroom: %v", err)
		}
		if err := ResizeSystemDisk(ctx, vm, 2); err != nil {
			return err
		}
		vm.DiskGiB, vm.LastDiskResizeID = 2, NewID()
		return CommitEdit(DefinitionsDir, vm)
	}); err != nil {
		t.Fatal(err)
	}
	run("systemctl", "stop", unit)
	if _, err := os.Stat(SystemDiskPath(id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a zvol boot should have no QCOW2 side file: %v", err)
	}

	repositoryPath := t.TempDir()
	if err := os.Chmod(repositoryPath, 0700); err != nil {
		t.Fatal(err)
	}
	if err := backup.Initialize(repositoryPath); err != nil {
		t.Fatal(err)
	}
	repository, err := backup.OpenRepository(repositoryPath)
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	pointID := NewID()
	first, err := backupLocalVMRevision(ctx, repository, id, pointID, DefinitionsDir, "/var/lib", vm.Revision())
	if err != nil {
		t.Fatal(err)
	}
	if again, err := backupLocalVMRevision(ctx, repository, id, pointID, DefinitionsDir, "/var/lib", vm.Revision()); err != nil || again.SHA256 != first.SHA256 {
		t.Fatalf("replayed backup changed the recovery point: %+v, %v", again, err)
	}
	point := backupRestorePoint(t, repository, pointID)
	definitions, states := t.TempDir(), t.TempDir()
	restored, err := restoreLocalVMBackup(ctx, point, BackupRestoreOptions{VMID: NewID()}, definitions, states, "")
	if err != nil || restored.ZFSVolume.Valid() || restored.SystemDiskBytes() != vm.SystemDiskBytes() {
		t.Fatalf("restore native source to standalone QCOW2: %+v, %v", restored, err)
	}
	ova := filepath.Join(base, "portable.ova")
	if _, err := exportVMRevision(ctx, VMExportSpec{VMID: id, Revision: vm.Revision()}, ova, DefinitionsDir, "/var/lib", ""); err != nil {
		t.Fatal(err)
	}
	imported, err := importLocalVM(ctx, Definition{Version: Version, ID: NewID(), Name: vm.Name, VCPUs: 1, MemoryMiB: 192},
		ova, "ova", definitions, states, "")
	if err != nil || imported.ZFSVolume.Valid() || imported.SystemDiskBytes() != vm.SystemDiskBytes() {
		t.Fatalf("restore exported disk to standalone QCOW2: %+v, %v", imported, err)
	}
	original, err := storage.OpenVMVolumeForRead(ctx, id, vol.Ref, vm.SystemDiskBytes())
	if err != nil {
		t.Fatal(err)
	}
	defer original.Close()
	for _, child := range []Definition{restored, imported} {
		layout, err := InspectVMState(states, child.ID)
		if err != nil || !layout.Disk {
			t.Fatalf("missing restored VM state: %+v, %v", layout, err)
		}
		cmp := exec.CommandContext(ctx, imageTool, "compare", "-f", "raw", "-F", "qcow2", importSource, layout.diskPath)
		cmp.ExtraFiles = []*os.File{original}
		if output, err := cmp.CombinedOutput(); err != nil {
			t.Fatalf("restored guest %s differs from the native source: %v: %s", child.ID, err, output)
		}
	}
	if err := original.Close(); err != nil {
		t.Fatal(err)
	}

	move := StorageMoveSpec{VMID: id, StorageMoveInput: StorageMoveInput{
		OperationID: NewID(), Revision: vm.Revision(), DestinationPoolGUID: destinationGUID,
		Requirements: storage.VMStorageRequirements{VMStorageConstraints: vm.StoragePolicy.Constraints, PoolGUIDs: []string{guid, destinationGUID}},
	}}
	moveUnit := storageMoveJobUnit + move.OperationID + ".service"
	t.Cleanup(func() {
		_ = exec.Command("systemctl", "stop", moveUnit).Run()
		if err := os.RemoveAll(filepath.Join(storageMoveJobs, move.OperationID)); err != nil {
			t.Errorf("remove private test job: %v", err)
		}
	})
	awaitMove := func(spec StorageMoveSpec) StorageMoveStatus {
		t.Helper()
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			status, err := DispatchVMStorageMove(ctx, spec.OperationID, spec)
			if err != nil {
				t.Fatal(err)
			}
			if status.State != "pending" {
				return status
			}
			select {
			case <-ticker.C:
			case <-ctx.Done():
				t.Fatalf("wait for host storage job: %v", ctx.Err())
			}
		}
	}
	run("zfs", "create", "-V", "1G", destination+"/capacity-test")
	if paused := awaitMove(move); paused.State != "paused" || paused.ErrorCode != storage.VMStorageCapacity {
		t.Fatalf("disk move should wait when the destination is below the policy's space reserve: %+v", paused)
	}
	if current, err := Load(DefinitionsDir, id); err != nil || current.Revision() != move.Revision || current.ZFSVolume != vol.Ref {
		t.Fatalf("a refused move changed the VM or its disk: %+v, %v", current, err)
	}
	run("zfs", "destroy", destination+"/capacity-test")
	if paused := awaitMove(move); paused.State != "paused" {
		t.Fatalf("polling a paused move should wait for an explicit relaunch: %+v", paused)
	}
	checkpoint := vol.Dataset + "@before-move"
	run("zfs", "snapshot", checkpoint)
	run("zfs", "hold", "bbhyper-test", checkpoint)
	sourceSnapshotGUID := run("zfs", "get", "-Hp", "-o", "value", "guid", checkpoint)
	move.Generation++
	held := awaitMove(move)
	if held.State != "paused" || held.ErrorCode != "vm_storage_move_source_in_use" ||
		held.Move.Source != vol.Ref || held.Move.Destination.PoolGUID != destinationGUID || held.Move.SourceReleased {
		t.Fatalf("the held source should be retained after cutover: %+v", held)
	}
	run("zfs", "release", "bbhyper-test", checkpoint)
	move.Generation++
	result := awaitMove(move)
	moved, err := Load(DefinitionsDir, id)
	if err != nil || result.State != "completed" || moved.ZFSVolume.PoolGUID != destinationGUID || moved.StoragePolicy != vm.StoragePolicy ||
		moved.StorageMove != result.Move || moved.StorageMove.Source != vol.Ref || !result.Move.SourceReleased {
		t.Fatalf("VM was not cut over to the verified disk: %+v, %v", moved, err)
	}
	if _, err := storage.ReadVMVolume(ctx, id, vol.Ref); !errors.Is(err, storage.ErrVMVolumeNotFound) {
		t.Fatalf("the source capacity should be released after resumption: %v", err)
	}
	if guid := run("zfs", "get", "-Hp", "-o", "value", "guid", destination+"/bbhyper-vm-"+id+"@before-move"); guid != sourceSnapshotGUID {
		t.Fatalf("retiring the source did not preserve the original snapshot GUID at the destination: %s", guid)
	}
	if snapshots := run("zfs", "list", "-Hp", "-d", "1", "-t", "snapshot", "-o", "name", destination+"/bbhyper-vm-"+id); snapshots != destination+"/bbhyper-vm-"+id+"@before-move" {
		t.Fatalf("the migration checkpoint was left on the destination: %s", snapshots)
	}
	if again := awaitMove(move); again != result {
		t.Fatalf("retry changed the committed move: %+v", again)
	}
	if err := Start(ctx, id); err != nil {
		t.Log(run("journalctl", "--no-pager", "-u", unit, "-u", "bbhyper-vm-disk.socket", "-u", "bbhyper-vm-disk@*.service"))
		t.Fatal(err)
	}
	awaitGuestSerial(t, ctx, SerialSocketPath(id))
}
