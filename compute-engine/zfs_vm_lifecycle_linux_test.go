//go:build linux

package compute

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"virtualization-platform/backup-engine"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
)

func TestNativeZFSVMColdCopies(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_ZFS_VM") != "1" || os.Geteuid() != 0 {
		t.Skip("requires a disposable Linux node with OpenZFS, BBHyper units and QEMU")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	runAs := func(t *testing.T, tool string, arguments ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, tool, arguments...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %s: %v: %s", tool, arguments[0], err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run := func(tool string, arguments ...string) string {
		t.Helper()
		return runAs(t, tool, arguments...)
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

	verifyAdapters := os.Getenv("BBHYPER_TEST_MULTIPLE_NICS") == "1"
	if verifyAdapters {
		if err := os.MkdirAll(network.GroupsDir, 0755); err != nil {
			t.Fatal(err)
		}
		group := network.PortGroup{VLAN: 3424, Name: "ZFS move fixture", Generation: network.GroupRevision("zfs-move-secondary")}
		if err := network.PublishGroupRecord(network.GroupsDir, network.GroupRecord{PortGroup: group, Revision: group.Generation}, false); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(filepath.Join(network.GroupsDir, "3424.json")) })
		adapters, err := NewVMAdditionalNetworkAdapters([]VMNetworkAdapter{
			{VMPort: network.VMPort{Slot: 1, VLAN: group.VLAN, Generation: group.Generation}},
		})
		if err != nil {
			t.Fatal(err)
		}
		vm.NetworkVLAN, vm.NetworkGeneration = 1, network.GroupRevision("builtin:1")
		vm.SetAdditionalNetworkAdapters(adapters)
		if err := CommitEdit(DefinitionsDir, vm); err != nil {
			t.Fatal(err)
		}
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
	awaitMove := func(t *testing.T, spec StorageMoveSpec) StorageMoveStatus {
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
	if paused := awaitMove(t, move); paused.State != "paused" || paused.ErrorCode != storage.VMStorageCapacity {
		t.Fatalf("disk move should wait when the destination is below the policy's space reserve: %+v", paused)
	}
	if current, err := Load(DefinitionsDir, id); err != nil || current.Revision() != move.Revision || current.ZFSVolume != vol.Ref {
		t.Fatalf("a refused move changed the VM or its disk: %+v, %v", current, err)
	}
	run("zfs", "destroy", destination+"/capacity-test")
	if paused := awaitMove(t, move); paused.State != "paused" {
		t.Fatalf("polling a paused move should wait for an explicit relaunch: %+v", paused)
	}
	checkpoint := vol.Dataset + "@before-move"
	run("zfs", "snapshot", checkpoint)
	run("zfs", "hold", "bbhyper-test", checkpoint)
	sourceSnapshotGUID := run("zfs", "get", "-Hp", "-o", "value", "guid", checkpoint)
	move.Generation++
	held := awaitMove(t, move)
	if held.State != "paused" || held.ErrorCode != "vm_storage_move_source_in_use" ||
		held.Move.Source != vol.Ref || held.Move.Destination.PoolGUID != destinationGUID || held.Move.SourceReleased {
		t.Fatalf("the held source should be retained after cutover: %+v", held)
	}
	run("zfs", "release", "bbhyper-test", checkpoint)
	move.Generation++
	result := awaitMove(t, move)
	moved, err := Load(DefinitionsDir, id)
	if err != nil || result.State != "completed" || moved.ZFSVolume.PoolGUID != destinationGUID || moved.StoragePolicy != vm.StoragePolicy ||
		moved.AdditionalNetworkAdapters != vm.AdditionalNetworkAdapters || moved.NetworkVLAN != vm.NetworkVLAN || moved.NetworkGeneration != vm.NetworkGeneration ||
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
	if again := awaitMove(t, move); again != result {
		t.Fatalf("retry changed the committed move: %+v", again)
	}
	if err := Start(ctx, id); err != nil {
		t.Log(run("journalctl", "--no-pager", "-u", unit, "-u", "bbhyper-vm-disk.socket", "-u", "bbhyper-vm-disk@*.service"))
		t.Fatal(err)
	}
	awaitGuestSerial(t, ctx, SerialSocketPath(id))
	t.Run("live-move-back", func(t *testing.T) {
		run := func(tool string, arguments ...string) string {
			t.Helper()
			return runAs(t, tool, arguments...)
		}
		const offset = 4 << 20
		payload := bytes.Repeat([]byte{0x19, 0x31, 0xba, 0x92}, (2<<20)/4)
		run("systemctl", "stop", unit)
		initial, err := storage.OpenVMVolumeDevice(ctx, id, moved.ZFSVolume, moved.SystemDiskBytes())
		if err != nil {
			t.Fatal(err)
		}
		boot := buildDiskMirrorGuest(t)
		_, bootErr := initial.WriteAt(boot, 0)
		_, payloadErr := initial.WriteAt(payload, offset)
		if err := errors.Join(bootErr, payloadErr, initial.Sync(), initial.Close()); err != nil {
			t.Fatal(err)
		}
		if err := Start(ctx, id); err != nil {
			t.Fatal(err)
		}
		pid := run("systemctl", "show", "--property=MainPID", "--value", unit)
		activePorts := func() map[uint8]string {
			t.Helper()
			result := make(map[uint8]string)
			for _, adapter := range vm.NetworkAdapters() {
				tap := network.TapName(network.VMPortID(id, adapter.Slot))
				result[adapter.Slot] = run("ovs-vsctl", "--timeout=3", "get", "Port", tap, "_uuid")
			}
			return result
		}
		portsBeforeMove := activePorts()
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
					t.Fatalf("guest write %d: %v", value, err)
				}
				if reply[0] != 'B' {
					break
				}
			}
			if reply[0] != value {
				t.Fatalf("guest acknowledged write %d, want %d", reply[0], value)
			}
		}
		write(1)
		live := StorageMoveSpec{VMID: id, Live: true, StorageMoveInput: StorageMoveInput{
			OperationID: NewID(), Revision: moved.Revision(), DestinationPoolGUID: guid,
			Requirements: move.Requirements,
		}}
		t.Cleanup(func() {
			_ = exec.Command("systemctl", "stop", storageMoveJobUnit+live.OperationID+".service").Run()
			if err := os.RemoveAll(filepath.Join(storageMoveJobs, live.OperationID)); err != nil {
				t.Errorf("remove private test job: %v", err)
			}
			if err := clearLiveStorageMove(DefinitionsDir, id); err != nil {
				t.Errorf("remove disposable live move journal: %v", err)
			}
		})
		beforeLive := destination + "/bbhyper-vm-" + id + "@before-move"
		if holds := run("zfs", "holds", "-H", beforeLive); !strings.Contains(holds, "\tbbhyper-test\t") {
			t.Fatalf("the cold move did not preserve the snapshot hold: %s", holds)
		}
		cancelBeforeCutover := live
		cancelBeforeCutover.OperationID = NewID()
		var discarded storage.VMVolumeRef
		if err := WithDefinitionLock(ctx, storageMoveJobs, true, func() error {
			_, err := moveLiveVMStorage(ctx, DefinitionsDir, id, cancelBeforeCutover.StorageMoveInput, func(move liveStorageMove) error {
				discarded = move.Receipt.Destination
				write(2)
				return errLiveStorageMoveCanceled
			})
			if !errors.Is(err, errLiveStorageMoveCanceled) {
				return err
			}
			return cancelLiveStorageMove(ctx, DefinitionsDir, cancelBeforeCutover)
		}); !errors.Is(err, errLiveStorageMoveCanceled) || !discarded.Valid() {
			t.Fatalf("canceling a synchronized live transfer with a snapshot hold failed: %v", err)
		}
		write(3)
		if _, err := storage.ReadVMVolume(ctx, id, discarded); !errors.Is(err, storage.ErrVMVolumeNotFound) {
			t.Fatalf("the canceled transfer left its replica behind: %v", err)
		}
		if current, err := Load(DefinitionsDir, id); err != nil || current.Revision() != moved.Revision() {
			t.Fatalf("the canceled transfer changed the source assignment: %+v, %v", current, err)
		}
		original, err := storage.OpenVMVolumeForRead(ctx, id, moved.ZFSVolume, moved.SystemDiskBytes())
		if err != nil {
			t.Fatal(err)
		}
		defer original.Close()
		verifyMirrorDisk(t, original, 3, payload, offset)
		if err := original.Close(); err != nil {
			t.Fatal(err)
		}
		if pending, err := DispatchVMStorageMove(ctx, live.OperationID, live); err != nil || pending.State != "pending" {
			t.Fatalf("start live disk move: %+v, %v", pending, err)
		}
		write(4)
		if paused := awaitMove(t, live); paused.State != "paused" || paused.ErrorCode != "vm_storage_move_source_in_use" ||
			paused.Move.SourceSealGUID == "" || paused.Move.Destination.PoolGUID != guid {
			t.Log(run("journalctl", "--no-pager", "-u", storageMoveJobUnit+live.OperationID+".service"))
			t.Fatalf("live cutover did not finish and retain the held source: %+v", paused)
		}
		write(5)
		if after := run("systemctl", "show", "--property=MainPID", "--value", unit); pid == "0" || after != pid {
			t.Fatalf("the VM process changed during live migration: %s to %s", pid, after)
		}
		cancel := live
		cancel.Cancel = true
		cancel.Generation++
		if _, err := DispatchVMStorageMove(ctx, live.OperationID, cancel); !errors.Is(err, ErrLiveStorageMoveCommitted) {
			t.Fatalf("cancellation was allowed after live cutover: %v", err)
		}
		run("zfs", "release", "bbhyper-test", beforeLive)
		live.Generation++
		result := awaitMove(t, live)
		if result.State != "completed" || result.Move.Source != moved.ZFSVolume || !result.Move.SourceReleased {
			t.Fatalf("the live move did not release its source: %+v", result)
		}
		if !maps.Equal(portsBeforeMove, activePorts()) {
			t.Fatal("live storage migration replaced an active network port")
		}
		if verifyAdapters {
			current, err := Load(DefinitionsDir, id)
			if err != nil || current.AdditionalNetworkAdapters != moved.AdditionalNetworkAdapters ||
				current.NetworkVLAN != moved.NetworkVLAN || current.NetworkGeneration != moved.NetworkGeneration {
				t.Fatalf("the saved VM lost its network configuration after live storage migration: %+v, %v", current, err)
			}
			t.Log("BBHYPER_NETWORK_ADAPTERS_SURVIVED_STORAGE_MOVE")
		}
		run("systemctl", "stop", unit)
		active, err := storage.OpenVMVolumeForRead(ctx, id, result.Move.Destination, moved.SystemDiskBytes())
		if err != nil {
			t.Fatal(err)
		}
		defer active.Close()
		verifyMirrorDisk(t, active, 5, payload, offset)
		if snapshot := run("zfs", "get", "-Hp", "-o", "value", "guid", pool+"/bbhyper-vm-"+id+"@before-move"); snapshot != sourceSnapshotGUID {
			t.Fatalf("live move changed the user's snapshot GUID: %s", snapshot)
		}
		if holds := run("zfs", "holds", "-H", pool+"/bbhyper-vm-"+id+"@before-move"); !strings.Contains(holds, "\tbbhyper-test\t") {
			t.Fatalf("the live move did not preserve the snapshot hold: %s", holds)
		}
	})
}
