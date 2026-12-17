//go:build linux

package compute

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
	"virtualization-platform/storage-engine"
)

func TestNativeMountedVMDiskMoves(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_MOUNTED_DATA_DISKS") != "1" || os.Geteuid() != 0 {
		t.Skip("requires a disposable Linux node with loop mounts, BBHyper units and QEMU")
	}
	if !VMFileStorageMoveReady() {
		t.Fatal("the installed VM disk and storage move units are required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	scratch := t.TempDir()
	run := func(tool string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, tool, args...)
		cmd.Dir = scratch
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v: %s", tool, args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	id := NewID()
	mounts := make(map[string]string, 2)
	mountStore := func(label string) string {
		t.Helper()
		image := filepath.Join(scratch, label+".img")
		mount := "/mnt/bbhyper-backup-volumes/test-" + id[:8] + "-" + label
		run("truncate", "-s", "3G", image)
		run("mkfs.ext4", "-F", "-q", image)
		if err := os.Mkdir(mount, 0700); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.Remove(mount); err != nil {
				t.Error(err)
			}
		})
		run("mount", "-o", "loop", image, mount)
		t.Cleanup(func() {
			if output, err := exec.Command("umount", mount).CombinedOutput(); err != nil {
				t.Errorf("unmount %s: %v: %s", mount, err, output)
			}
		})
		choices, err := backup.VMDataStoreChoices(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, choice := range choices {
			if choice.Name == filepath.Base(mount) {
				mounts[choice.ID] = mount
				return choice.ID
			}
		}
		t.Fatalf("the mounted datastore was not offered: %s", mount)
		return ""
	}
	source, destination := mountStore("source"), mountStore("destination")
	vm := Definition{Version: Version, ID: id, Name: "Mounted disk move", VCPUs: 1, MemoryMiB: 192, DiskGiB: 1,
		DataDiskController: true, SystemDiskStorageID: source}
	if os.Getenv("BBHYPER_TEST_MOVE_IMPORTED") == "1" {
		path := filepath.Join(scratch, "source.qcow2")
		run("qemu-img", "create", "-f", "qcow2", path, "1G")
		run("qemu-io", "-f", "qcow2", "-c", "write -P 42 32M 64k", path)
		checksum := run("sha256sum", path)
		absent := vm
		absent.SystemDiskStorageID = NewID()
		if _, err := importLocalVM(ctx, absent, path, "qcow2", DefinitionsDir, "/var/lib", t.TempDir()); err == nil {
			t.Fatal("unavailable import target accepted")
		}
		var err error
		vm, err = importLocalVM(ctx, vm, path, "qcow2", DefinitionsDir, "/var/lib", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if vm.ImportedDisk.Request == "" || vm.SystemDiskStorageID != source || checksum != run("sha256sum", path) {
			t.Fatal("invalid import receipt, target or source")
		}
		if err := VerifyMountedSystemDisk(ctx, vm); err != nil {
			t.Fatal(err)
		}
		for _, receipt := range []string{"", strings.Repeat("b", 64)} {
			bad := vm
			bad.ImportedDisk.Request = receipt
			if receipt == "" {
				bad.ImportedDisk = ImportedDisk{}
			}
			if err := VerifyMountedSystemDisk(ctx, bad); err == nil {
				t.Fatal("missing or wrong receipt accepted")
			}
		}
	} else {
		if err := ProvisionMountedSystemDisk(ctx, vm); err != nil {
			t.Fatal(err)
		}
		if err := Save(DefinitionsDir, vm); err != nil {
			t.Fatal(err)
		}
	}
	imported := vm.ImportedDisk
	unit := "bbhyper-vm@" + id + ".service"
	t.Cleanup(func() {
		_ = exec.Command("systemctl", "stop", unit).Run()
		_ = exec.Command("systemctl", "clean", "--what=state", unit).Run()
		if err := os.Remove(filepath.Join(DefinitionsDir, id+".json")); err != nil {
			t.Error(err)
		}
	})
	assigned := VMDataDisk{ID: NewID(), Slot: 1, SizeGiB: 1, StorageID: source, StorageGeneration: strings.Repeat("a", 64)}
	var err error
	vm, err = recordLocalVMDataDisk(ctx, DefinitionsDir, "", vm, assigned)
	if err != nil {
		t.Fatal(err)
	}
	diskPath := func(diskID string) string {
		if diskID == "" {
			return filepath.Join(mounts[vm.SystemDiskStorageID], storage.LocalVMSystemDirectory, mountedSystemDiskName(id))
		}
		disk := vm.DataDisks[0]
		return filepath.Join(mounts[disk.StorageID], ".bbhyper-vm-data-disks", disk.mountedLocation().directory(id), disk.fileName())
	}
	boot := filepath.Join(scratch, "boot.raw")
	if err := os.WriteFile(boot, buildDiskMirrorGuest(t), 0600); err != nil {
		t.Fatal(err)
	}
	run("qemu-io", "-f", "qcow2", "-c", "write -s boot.raw 0 512", diskPath(""))
	run("qemu-io", "-f", "qcow2", "-c", "write -P 23 4M 64k", diskPath(""))
	run("qemu-io", "-f", "qcow2", "-c", "write -P 57 4M 64k", diskPath(assigned.ID))

	t.Run("local QCOW2 replica", func(t *testing.T) {
		checkLocalQCOW2Replica(t, ctx, vm, assigned.ID, source, destination, diskPath)
	})

	archive := t.TempDir()
	if err := os.Chmod(archive, 0700); err != nil {
		t.Fatal(err)
	}
	if err := backup.Initialize(archive); err != nil {
		t.Fatal(err)
	}
	repository, err := backup.OpenRepository(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	backupPoint := func() backup.RecoveryPoint {
		t.Helper()
		point, err := backupLocalVMRevision(ctx, repository, id, NewID(), DefinitionsDir, "/var/lib", vm.Revision())
		if err != nil {
			t.Fatal(err)
		}
		return point
	}
	checkMovedBackup := func(base backup.RecoveryPoint, label string) backup.RecoveryPoint {
		t.Helper()
		point := backupPoint()
		data, exists := point.Manifest.ChunkedDataDisks[assigned.ID]
		if point.Manifest.ChunkedDisk == nil || point.Manifest.ChunkedDisk.Mode != backup.IncrementalDiskBackup ||
			point.Manifest.ChunkedDisk.BasePointID != base.Manifest.ID || !exists ||
			data.Mode != backup.IncrementalDiskBackup || data.BasePointID != base.Manifest.ID {
			t.Log(run("journalctl", "--no-pager", "-u", "bbhyper-vm-storage-move@*", "-o", "cat"))
			t.Fatalf("%s checkpoint did not continue from %s: system=%+v data=%+v", label,
				base.Manifest.ID, point.Manifest.ChunkedDisk, data)
		}
		recovery, err := repository.OpenPoint(point.Manifest.ID)
		if err != nil {
			t.Fatal(err)
		}
		defer recovery.Close()
		for _, diskID := range []string{"", assigned.ID} {
			target := filepath.Join(scratch, label+"-"+diskID+".qcow2")
			if _, err := RestoreBackupDisk(ctx, recovery, diskID, target); err != nil {
				t.Fatal(err)
			}
			run(imageTool, "compare", "-f", "qcow2", "-F", "qcow2", diskPath(diskID), target)
		}
		return point
	}
	beforeOfflineMove := backupPoint()
	run("qemu-io", "-f", "qcow2", "-c", "write -P 19 14M 64k", diskPath(""))
	run("qemu-io", "-f", "qcow2", "-c", "write -P 27 18M 64k", diskPath(assigned.ID))

	move := func(diskID, store string, live bool, whileMoving func()) {
		t.Helper()
		oldPath := diskPath(diskID)
		spec := StorageMoveSpec{VMID: id, Live: live, StorageMoveInput: StorageMoveInput{
			OperationID: NewID(), Revision: vm.Revision(), DataDiskID: diskID, DestinationStorageID: store,
		}}
		job := storageMoveJobUnit + spec.OperationID + ".service"
		t.Cleanup(func() {
			_ = exec.Command("systemctl", "stop", job).Run()
			if err := os.RemoveAll(filepath.Join(storageMoveJobs, spec.OperationID)); err != nil {
				t.Error(err)
			}
		})
		t.Logf("move disk %q to datastore %s (live=%t)", diskID, store, live)
		pending, err := DispatchVMStorageMove(ctx, spec.OperationID, spec)
		if err != nil || pending.State != "pending" {
			t.Fatalf("dispatch disk move: %+v, %v", pending, err)
		}
		if whileMoving != nil {
			whileMoving()
		}
		deadline := time.Now().Add(time.Minute)
		for time.Now().Before(deadline) {
			status, err := DispatchVMStorageMove(ctx, spec.OperationID, spec)
			if err == nil && status.State == "pending" {
				time.Sleep(200 * time.Millisecond)
				continue
			}
			if err != nil || status.State != "completed" || !status.Valid(spec) {
				t.Log(run("journalctl", "--no-pager", "-u", job))
				t.Fatalf("finish disk move: %+v, %v", status, err)
			}
			current, err := Load(DefinitionsDir, id)
			if err != nil || current.FileStorageMove != status.Move || !status.Move.matchesFileDefinition(current) ||
				current.DataDisks[0].ID != assigned.ID || current.DataDisks[0].Slot != assigned.Slot {
				t.Fatalf("the saved disk placement or SCSI slot changed unexpectedly: %+v, %v", current, err)
			}
			vm = current
			if imported.Request != "" {
				if vm.ImportedDisk != imported {
					t.Fatal("disk move changed the import receipt")
				}
				if err := VerifyMountedSystemDisk(ctx, vm); err != nil {
					t.Fatal(err)
				}
				if !live {
					run("qemu-io", "-r", "-f", "qcow2", "-c", "read -P 42 32M 64k", diskPath(""))
				}
			}
			if _, err := os.Stat(oldPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the source image was not released: %s: %v", oldPath, err)
			}
			return
		}
		t.Log(run("journalctl", "--no-pager", "-u", job))
		t.Fatal("the storage move did not finish")
	}
	for _, diskID := range []string{"", assigned.ID} {
		assertSnapshots := func(want uint32) {
			t.Helper()
			layout, err := InspectVMDisks(ctx, "/var/lib", vm)
			if err != nil {
				t.Fatal(err)
			}
			observed := layout.SystemDisk
			if diskID != "" {
				observed = ObserveVMDataDiskStorage(ctx, vm.ID, layout, vm.DataDisks[0])
			}
			if observed.SnapshotDependencies == nil || observed.SnapshotDependencies.Snapshots != want {
				t.Fatalf("disk %q did not report %d snapshots: %+v", diskID, want, observed.SnapshotDependencies)
			}
		}
		run("qemu-img", "snapshot", "-c", "before-move", diskPath(diskID))
		assertSnapshots(1)
		digest := strings.Fields(run("sha256sum", diskPath(diskID)))[0]
		move(diskID, destination, false, nil)
		assertSnapshots(1)
		if listing := run("qemu-img", "snapshot", "-l", diskPath(diskID)); !strings.Contains(listing, "before-move") {
			t.Fatalf("snapshot was lost during the offline move: %s", listing)
		}
		if moved := strings.Fields(run("sha256sum", diskPath(diskID)))[0]; moved != digest {
			t.Fatal("offline QCOW2 copy changed the image bytes")
		}
		run("qemu-img", "snapshot", "-d", "before-move", diskPath(diskID))
		assertSnapshots(0)
	}
	run("qemu-io", "-f", "qcow2", "-c", "write -P 39 22M 64k", diskPath(""))
	run("qemu-io", "-f", "qcow2", "-c", "write -P 47 26M 64k", diskPath(assigned.ID))
	afterOfflineMove := checkMovedBackup(beforeOfflineMove, "offline")
	t.Log("both restored disks matched after incremental backup through the offline storage move")

	// Copy the actual metadata along with the image, as external filesystem
	// tools can do. The copied proof must never authorize the new inode.
	clonePath := filepath.Join(scratch, "copied-lineage.qcow2")
	run("cp", "--preserve=xattr", "--sparse=always", diskPath(assigned.ID), clonePath)
	clone, cloneInfo, err := openImportDisk(clonePath)
	if err != nil {
		t.Fatal(err)
	}
	defer clone.Close()
	if _, err := unix.Fgetxattr(int(clone.Fd()), backupCheckpointAttribute, nil); err != nil {
		t.Fatal(err)
	}
	cloneDisk := diskConverterInput(clone, cloneInfo)
	if origin := backupCheckpointIdentity(cloneDisk, id, assigned.ID); origin != "" ||
		afterOfflineMove.Manifest.ChunkedDataDisks[assigned.ID].SourceIdentity == "" {
		t.Fatal("an unapproved file copy inherited the original checkpoint")
	}

	bitmap := "bbh-cbt-abcdef1234567890-" + NewID()
	for _, diskID := range []string{"", assigned.ID} {
		run(imageTool, "bitmap", "--add", "-g", "65536", "-f", "qcow2", diskPath(diskID), bitmap)
	}
	run(imageTool, "bitmap", "--add", "-f", "qcow2", diskPath(assigned.ID), "foreign-bitmap")
	runTrackingWorker := func(writeMount string, args ...string) []byte {
		t.Helper()
		result := filepath.Join(scratch, "tracking-result.json")
		diagnostics := filepath.Join(scratch, "tracking-error.log")
		for _, path := range []string{result, diagnostics} {
			if err := os.WriteFile(path, nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		launch := []string{"--quiet", "--collect", "--no-ask-password", "--service-type=oneshot",
			"-p", "TimeoutStartSec=12s", "-p", "StandardOutput=file:" + result, "-p", "StandardError=file:" + diagnostics,
			"-p", "ProtectSystem=strict", "-p", "PrivateNetwork=yes", "-p", "NoNewPrivileges=yes",
			"-p", "RestrictAddressFamilies=AF_UNIX AF_NETLINK"}
		if writeMount != "" {
			launch = append(launch, "-p", `ReadWritePaths="`+writeMount+`"`)
		}
		launch = append(launch, "/usr/lib/bbhyper/bbhyper-compute")
		cmd := exec.CommandContext(ctx, "/usr/bin/systemd-run", append(launch, args...)...)
		if output, err := cmd.CombinedOutput(); err != nil {
			detail, _ := os.ReadFile(diagnostics)
			t.Fatalf("tracking worker %v: %v: %s %s", args, err, output, detail)
		}
		body, err := os.ReadFile(result)
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	resetMountedTracking := func() {
		t.Helper()
		reportJSON := runTrackingWorker("", "backup-tracking", id)
		var before BackupTrackingReport
		if err := json.Unmarshal(reportJSON, &before); err != nil || !before.Valid(id) ||
			before.State != BackupTrackingActive || len(before.DataDisks) != 1 || before.DataDisks[0].ResetRevision == "" {
			t.Fatalf("read-only worker did not report both mounted disks: %s (%v)", reportJSON, err)
		}
		writeMount, err := VMBackupTrackingWriteMount(ctx, id, assigned.ID)
		if err != nil || writeMount != mounts[vm.DataDisks[0].StorageID] {
			t.Fatalf("unexpected write mount %q: %v", writeMount, err)
		}
		resultJSON := runTrackingWorker(writeMount, "backup-tracking-reset", id, before.DataDisks[0].ResetRevision, "--confirm", "--disk", assigned.ID)
		var result BackupTrackingResetResult
		if err := json.Unmarshal(resultJSON, &result); err != nil || !result.Valid(id, assigned.ID) ||
			result.Report == nil || result.Report.State != BackupTrackingActive || result.Report.ResetRevision != before.ResetRevision {
			t.Fatalf("worker did not isolate the mounted data reset: %s (%v)", resultJSON, err)
		}
	}
	resetMountedTracking()
	run(imageTool, "bitmap", "--add", "-g", "65536", "-f", "qcow2", diskPath(assigned.ID), bitmap)

	verifySlot := func() {
		t.Helper()
		if err := withMonitor(ctx, SocketPath(id), func(m *qmp) error {
			var slot uint8
			err := m.callWith("qom-get", map[string]string{
				"path": "/machine/peripheral/" + assigned.deviceID(), "property": "scsi-id",
			}, &slot)
			if err != nil || slot != assigned.Slot {
				return fmt.Errorf("expected data disk at SCSI %d, found %d: %v", assigned.Slot, slot, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	start := func() {
		t.Helper()
		if err := Start(ctx, id); err != nil {
			t.Log(run("journalctl", "--no-pager", "-u", unit))
			t.Fatal(err)
		}
		verifySlot()
	}
	stopCleanly := func() {
		t.Helper()
		if err := withMonitor(ctx, SocketPath(id), func(m *qmp) error { return m.call("quit", nil) }); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if power, err := PowerState(ctx, id); err == nil && power == "stopped" {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("QEMU did not exit cleanly")
	}
	start()
	resetMountedTracking()
	if err := withMonitor(ctx, SocketPath(id), func(m *qmp) error {
		block, err := m.attachedDataDisk(vm.DataDisks[0])
		if err != nil {
			return err
		}
		if block == nil || len(block.Bitmaps) != 1 || block.Bitmaps[0].Name != "foreign-bitmap" {
			return fmt.Errorf("live reset did not preserve the foreign bitmap: %+v", block)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	t.Log("verified isolated offline and live CBT reset through systemd on mounted storage")
	stopCleanly()
	beforeLiveMove := backupPoint()
	// Keep changes from before the live move outside the guest's serial-test
	// write range. A post-pivot write to the same block cannot mask a lost map.
	run("qemu-io", "-f", "qcow2", "-c", "write -P 65 34M 64k", diskPath(""))
	run("qemu-io", "-f", "qcow2", "-c", "write -P 71 38M 64k", diskPath(assigned.ID))
	start()
	namespace, err := repository.CheckpointNamespace()
	if err != nil {
		t.Fatal(err)
	}
	lastBitmap := "bbh-cbt-" + namespace + "-" + beforeLiveMove.Manifest.ID
	if err := withMonitor(ctx, SocketPath(id), func(m *qmp) error {
		system, err := qmpSystemDisk(m)
		if err != nil {
			return err
		}
		data, err := m.attachedDataDisk(vm.DataDisks[0])
		if err != nil {
			return err
		}
		if !persistentMirrorBitmaps(system)[lastBitmap] || data == nil || !persistentMirrorBitmaps(*data)[lastBitmap] {
			return fmt.Errorf("backup bitmap %s was not usable before the move: system=%+v data=%+v",
				lastBitmap, system.Bitmaps, data)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	pid := run("systemctl", "show", "--property=MainPID", "--value", unit)
	guest := dialMirrorGuest(t, ctx, SerialSocketPath(id))
	defer guest.Close()
	write := func(command byte) {
		t.Helper()
		if err := guest.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := guest.Write([]byte{command}); err != nil {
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
		if reply[0] != command&0x7f {
			t.Fatalf("guest acknowledged write %d, want %d", reply[0], command&0x7f)
		}
	}
	t.Run("live QCOW2 replica", func(t *testing.T) {
		checkLiveLocalQCOW2Replica(t, ctx, vm, assigned.ID, source, mountStore("scratch"), write)
	})
	write(1)
	write(0x81)
	move("", source, true, func() { write(2) })
	write(3)
	move(assigned.ID, source, true, func() { write(0x82) })
	write(0x83)
	verifySlot()
	if after := run("systemctl", "show", "--property=MainPID", "--value", unit); pid == "0" || after != pid {
		t.Fatalf("live move changed the guest process: %s to %s", pid, after)
	}
	if err := withMonitor(ctx, SocketPath(id), func(m *qmp) error {
		system, err := qmpSystemDisk(m)
		if err != nil {
			return err
		}
		data, err := m.attachedDataDisk(vm.DataDisks[0])
		if err != nil {
			return err
		}
		if !persistentMirrorBitmaps(system)[lastBitmap] || data == nil || !persistentMirrorBitmaps(*data)[lastBitmap] {
			return fmt.Errorf("live checkpoint did not reach both target nodes: system=%+v data=%+v", system.Bitmaps, data)
		}
		return nil
	}); err != nil {
		t.Log(run("journalctl", "--no-pager", "-u", "bbhyper-vm-storage-move@*", "-o", "cat"))
		t.Fatal(err)
	}
	if err := guest.Close(); err != nil {
		t.Fatal(err)
	}
	stopCleanly()
	for _, diskID := range []string{"", assigned.ID} {
		path := diskPath(diskID)
		file, info, err := openImportDisk(path)
		if err != nil {
			t.Fatal(err)
		}
		disk := diskConverterInput(file, info)
		origin := backupCheckpointIdentity(disk, id, diskID)
		image, inspectErr := inspectBackupQCOW2(ctx, disk)
		file.Close()
		if inspectErr != nil || !hasBackupBitmap(image, lastBitmap) {
			t.Fatalf("checkpoint %s did not persist for disk %q after stop: %+v (%v)", lastBitmap, diskID,
				image.FormatSpecific.Data.Bitmaps, inspectErr)
		}
		expected := beforeLiveMove.Manifest.ChunkedDisk.SourceIdentity
		if diskID != "" {
			expected = beforeLiveMove.Manifest.ChunkedDataDisks[diskID].SourceIdentity
		}
		if origin != expected {
			t.Fatalf("the moved disk %q has checkpoint identity %s, expected %s", diskID, origin, expected)
		}
	}
	afterLiveMove := checkMovedBackup(beforeLiveMove, "live")
	t.Log("both restored disks matched with changes made before and after the live storage move")
	movedData, _, err := openImportDisk(diskPath(assigned.ID))
	if err != nil {
		t.Fatal(err)
	}
	err = unix.Fsetxattr(int(movedData.Fd()), backupCheckpointAttribute, []byte("damaged-origin"), unix.XATTR_REPLACE)
	movedData.Close()
	if err != nil {
		t.Fatal(err)
	}
	fallback := backupPoint()
	fallbackData := fallback.Manifest.ChunkedDataDisks[assigned.ID]
	if fallback.Manifest.ChunkedDisk == nil || fallback.Manifest.ChunkedDisk.BasePointID != afterLiveMove.Manifest.ID ||
		fallbackData.Mode != backup.FullDiskBackup || fallbackData.SourceIdentity == "" ||
		fallbackData.SourceIdentity == afterLiveMove.Manifest.ChunkedDataDisks[assigned.ID].SourceIdentity {
		t.Fatalf("damaged data proof did not trigger independent full fallback: system=%+v data=%+v",
			fallback.Manifest.ChunkedDisk, fallbackData)
	}
	checkMovedBackup(fallback, "fresh-checkpoint")
	t.Log("a damaged proof forced a full read of just that disk and seeded the next incremental backup")
	path := diskPath(assigned.ID)
	stale := "bbh-cbt-1111111111111111-" + NewID()
	const healthy = "external-resize-probe"
	run("qemu-img", "bitmap", "--add", path, stale)
	abandonResizeBitmaps(t, ctx, path, stale)
	run("qemu-img", "bitmap", "--add", path, healthy)
	start()
	pid = run("systemctl", "show", "--property=MainPID", "--value", unit)
	guest = dialMirrorGuest(t, ctx, SerialSocketPath(id))
	defer guest.Close()
	resize := func(request VMDataDiskResize) error {
		t.Helper()
		return WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
			current, err := Load(DefinitionsDir, vm.ID)
			if err != nil {
				return err
			}
			updated, err := ResizeVMDataDisk(ctx, DefinitionsDir, current, request)
			if err == nil {
				vm = updated
			}
			return err
		})
	}
	liveGrowth := VMDataDiskResize{OperationID: NewID(), Revision: vm.Revision(), DiskID: assigned.ID, SizeGiB: 2}
	status, err := observeLiveDataDisk(ctx, SocketPath(id), vm.DataDisks[0])
	if err != nil || !status.attached || !slices.ContainsFunc(status.medium.Bitmaps, func(bitmap runtimeDiskBitmap) bool {
		return bitmap.Name == stale && bitmap.Inconsistent
	}) {
		t.Fatalf("QEMU did not load the abandoned data-disk bitmap as inconsistent: %+v %v", status, err)
	}
	if err := resize(liveGrowth); err != nil {
		t.Fatal(err)
	}
	if err := resize(liveGrowth); err != nil || vm.DataDisks[0].SizeGiB != 2 || vm.DiskGiB != 1 {
		t.Fatalf("a repeated live resize changed the wrong disk or failed: %v", err)
	}
	if status, err := observeLiveDataDisk(ctx, SocketPath(id), vm.DataDisks[0]); err != nil ||
		!status.attached || status.medium.Image.VirtualSize != 2<<30 {
		t.Fatalf("the running guest did not have the 2 GiB data disk: %+v %v", status, err)
	} else if !slices.ContainsFunc(status.medium.Bitmaps, func(bitmap runtimeDiskBitmap) bool {
		return bitmap.Name == healthy && !bitmap.Inconsistent
	}) || slices.ContainsFunc(status.medium.Bitmaps, func(bitmap runtimeDiskBitmap) bool {
		return bitmap.Name == stale
	}) {
		t.Fatalf("live growth did not preserve the healthy bitmap and remove the abandoned one: %+v", status.medium.Bitmaps)
	}
	if after := run("systemctl", "show", "--property=MainPID", "--value", unit); pid == "0" || after != pid {
		t.Fatalf("live move or resize changed the guest process: %s to %s", pid, after)
	}
	if err := guest.Close(); err != nil {
		t.Fatal(err)
	}
	stopCleanly()
	start()
	guest = dialMirrorGuest(t, ctx, SerialSocketPath(id))
	defer guest.Close()
	write(4)
	write(0x85)
	stopCleanly()
	for _, check := range []struct {
		id      string
		written uint16
		seed    byte
		label   string
	}{{"", 4, 23, "system"}, {assigned.ID, 5, 57, "data"}} {
		raw := filepath.Join(scratch, check.label+".raw")
		run("qemu-img", "convert", "-f", "qcow2", "-O", "raw", diskPath(check.id), raw)
		file, err := os.Open(raw)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		verifyMirrorDisk(t, file, check.written, bytes.Repeat([]byte{check.seed}, 64<<10), 4<<20)
	}

	move(assigned.ID, destination, false, nil)
	stoppedGrowth := VMDataDiskResize{OperationID: NewID(), Revision: vm.Revision(), DiskID: assigned.ID, SizeGiB: 3}
	run("qemu-img", "snapshot", "-c", "resize-guard", diskPath(assigned.ID))
	if err := resize(stoppedGrowth); !errors.Is(err, ErrDiskResizeUnsupported) {
		t.Fatalf("resize did not reject an internal snapshot: %v", err)
	}
	if err := EnsureVMStorageMoveIdle(DefinitionsDir, id); err != nil {
		t.Fatalf("rejected growth left a stale operation lock: %v", err)
	}
	if !strings.Contains(run("qemu-img", "snapshot", "-l", diskPath(assigned.ID)), "resize-guard") {
		t.Fatal("rejected growth unexpectedly changed snapshots")
	}
	run("qemu-img", "snapshot", "-d", "resize-guard", diskPath(assigned.ID))
	path = diskPath(assigned.ID)
	run("qemu-img", "bitmap", "--add", path, stale)
	abandonResizeBitmaps(t, ctx, path, stale, healthy)
	beforeBlocked := strings.Fields(run("sha256sum", path))[0]
	if err := resize(stoppedGrowth); !errors.Is(err, ErrDiskResizeExternalBitmap) {
		t.Fatalf("stopped growth did not report the inconsistent external bitmap: %v", err)
	}
	if err := EnsureVMStorageMoveIdle(DefinitionsDir, id); err != nil {
		t.Fatalf("the external bitmap left an operation lock: %v", err)
	}
	if got := strings.Fields(run("sha256sum", path))[0]; got != beforeBlocked {
		t.Fatal("a resize blocked by an external bitmap changed the image")
	}
	run("qemu-img", "bitmap", "--remove", path, healthy)
	run("qemu-img", "bitmap", "--add", path, healthy)
	// Interrupt after a native qemu-img resize before the definition update.
	if err := WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		disk := vm.DataDisks[0]
		file, err := openMountedVMDataDisk(ctx, vm.ID, disk, os.O_RDWR)
		if err != nil {
			return err
		}
		defer file.Close()
		stamp, err := stampMoveDisk(file)
		if err != nil {
			return err
		}
		return growStoppedDataDisk(ctx, file, disk, 3<<30, func() error {
			return writePrivateJobRecord(DefinitionsDir, dataDiskResizeName(id),
				dataDiskResizeRecord{Request: stoppedGrowth, Original: disk, Stamp: stamp})
		})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ChangePower(ctx, id, PowerStart); !errors.Is(err, ErrDataDiskResizeInProgress) {
		t.Fatalf("startup during an unconfirmed resize returned %v", err)
	}
	if err := resize(stoppedGrowth); err != nil || vm.DataDisks[0].SizeGiB != 3 || vm.DiskGiB != 1 {
		t.Fatalf("resize recovery did not commit the 3 GiB data disk: %v", err)
	}
	if err := EnsureVMStorageMoveIdle(DefinitionsDir, id); err != nil {
		t.Fatal(err)
	}
	var grownImage diskImage
	if err := json.Unmarshal([]byte(run("qemu-img", "info", "--output=json", path)), &grownImage); err != nil {
		t.Fatal(err)
	}
	grownBitmaps := grownImage.FormatSpecific.Data.Bitmaps
	if grownImage.VirtualSize != 3<<30 || len(grownBitmaps) != 1 ||
		grownBitmaps[0].Name != healthy || slices.Contains(grownBitmaps[0].Flags, "in-use") {
		t.Fatalf("stopped growth did not preserve the healthy bitmap: %+v", grownImage)
	}
	resizedBackup := backupPoint()
	if system := resizedBackup.Manifest.ChunkedDisk; system == nil || system.Mode != backup.IncrementalDiskBackup {
		t.Fatalf("resizing the data disk reset system-disk tracking: %+v", system)
	}
	if data := resizedBackup.Manifest.ChunkedDataDisks[assigned.ID]; data.Mode != backup.FullDiskBackup {
		t.Fatalf("the expanded data disk did not receive a new full backup: %+v", data)
	}
	t.Log("BBHYPER_VM_DATA_DISK_RESIZED Live QMP growth kept the same VM and SCSI slot; stopped QCOW2 growth recovered after a missing definition update")
	t.Log("BBHYPER_VM_DISK_RESIZE_BITMAPS Live and stopped growth preserved healthy bitmaps and discarded inconsistent managed ones; an external inconsistent bitmap blocked changes")

	diskBefore := vm.DataDisks[0]
	before := strings.Fields(run("sha256sum", diskPath(assigned.ID)))[0]
	if vm.SystemDiskStorageID != source || diskBefore.StorageID != destination {
		t.Fatal("expected separate system and data stores")
	}
	bootChecksum := run("sha256sum", diskPath(""))
	run("umount", mounts[source])
	bootErr := Start(ctx, id)
	state, stateErr := PowerState(ctx, id)
	run("mount", "-o", "loop", filepath.Join(scratch, "source.img"), mounts[source])
	if !errors.Is(bootErr, ErrMountedSystemDisk) || stateErr != nil || state != "stopped" {
		t.Fatalf("missing system store: start=%v state=%s err=%v", bootErr, state, stateErr)
	}
	if err := VerifyMountedSystemDisk(ctx, vm); err != nil || bootChecksum != run("sha256sum", diskPath("")) || before != strings.Fields(run("sha256sum", diskPath(assigned.ID)))[0] {
		t.Fatalf("disk contents or placement changed after rejected startup: %v", err)
	}
	t.Log("BBH_MISSING_SYSTEM_STORE_REJECTED")
	changeConnection := func(connected bool) error {
		return WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
			runtime, err := PowerState(ctx, id)
			if err != nil {
				return err
			}
			result, err := SetVMDataDiskConnection(ctx, DefinitionsDir, "/var/lib", vm, assigned.ID, NewID(), runtime, connected)
			if err == nil {
				vm = result
			}
			return err
		})
	}
	if err := changeConnection(false); err != nil {
		t.Fatal(err)
	}
	persisted, err := Load(DefinitionsDir, vm.ID)
	if err != nil || persisted != vm || !persisted.DataDisks[0].Disconnected || persisted.Version != DisconnectedDataDisksVersion {
		t.Fatalf("the disconnected disk was not preserved in the saved definition: %v", err)
	}
	layout, err := InspectVMState("/var/lib", vm.ID)
	if err != nil {
		t.Fatal(err)
	}
	backupSource, err := openStoppedVMSource(ctx, persisted, layout, nil)
	if err != nil {
		t.Fatal(err)
	}
	hasDisk := slices.ContainsFunc(backupSource.files, func(file backupSourceFile) bool { return file.name == diskBefore.fileName() })
	backupSource.close()
	if !hasDisk {
		t.Fatal("the disconnected disk was excluded from cold backup")
	}
	run("umount", mounts[destination])
	if err := Start(ctx, id); err != nil {
		t.Log(run("journalctl", "--no-pager", "-u", unit))
		t.Fatal(err)
	}
	if status, err := observeLiveDataDisk(ctx, SocketPath(id), vm.DataDisks[0]); err != nil || status != (liveDataDiskState{}) {
		t.Fatalf("a disconnected disk had a QEMU device, block node or descriptor: %+v, %v", status, err)
	}
	if err := changeConnection(true); !errors.Is(err, ErrVMDataDiskInactive) {
		t.Fatalf("reconnecting the disk while running returned %v", err)
	}
	run("systemctl", "stop", unit)
	if err := changeConnection(true); !errors.Is(err, ErrVMDataDiskUnavailable) {
		t.Fatalf("reconnecting with a missing datastore returned %v", err)
	}
	run("mount", "-o", "loop", filepath.Join(scratch, "destination.img"), mounts[destination])
	if err := changeConnection(true); err != nil {
		t.Fatal(err)
	}
	if vm.DataDisks[0] != diskBefore || strings.Fields(run("sha256sum", diskPath(assigned.ID)))[0] != before {
		t.Fatal("reconnection changed the disk identity, assignment or image content")
	}
	start()
	run("systemctl", "stop", unit)
	t.Log("BBHYPER_VM_DATA_DISK_RECONNECTED The guest booted without the unmounted datastore and reconnected the original QCOW2 at the same SCSI slot")

	target := Definition{Version: Version, ID: NewID(), Name: "Existing data disk recipient",
		VCPUs: 1, MemoryMiB: 192, DiskGiB: 1, SystemDiskStorageID: source}
	if err := ProvisionMountedSystemDisk(ctx, target); err != nil {
		t.Fatal(err)
	}
	if err := Save(DefinitionsDir, target); err != nil {
		t.Fatal(err)
	}
	targetUnit := "bbhyper-vm@" + target.ID + ".service"
	t.Cleanup(func() {
		_ = exec.Command("systemctl", "stop", targetUnit).Run()
		_ = exec.Command("systemctl", "clean", "--what=state", targetUnit).Run()
		if err := os.Remove(filepath.Join(DefinitionsDir, target.ID+".json")); err != nil {
			t.Error(err)
		}
	})
	targetSystem := filepath.Join(mounts[source], storage.LocalVMSystemDirectory, mountedSystemDiskName(target.ID))
	run("qemu-io", "-f", "qcow2", "-c", "write -s boot.raw 0 512", targetSystem)
	original, err := os.Stat(diskPath(assigned.ID))
	if err != nil {
		t.Fatal(err)
	}
	run("qemu-img", "snapshot", "-c", "before-transfer", diskPath(assigned.ID))
	transferHash := strings.Fields(run("sha256sum", diskPath(assigned.ID)))[0]
	transferSpec := VMDataDiskTransferSpec{
		VMDataDiskTransfer: VMDataDiskTransfer{SourceVMID: vm.ID, SourceRevision: vm.Revision(), DiskID: assigned.ID},
		TargetVMID:         target.ID, TargetRevision: target.Revision(), OperationID: NewID(),
	}
	transfer := func(spec VMDataDiskTransferSpec) (string, error) {
		var revision string
		err := WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
			var err error
			revision, err = TransferVMDataDisk(ctx, DefinitionsDir, spec, PowerState)
			return err
		})
		return revision, err
	}
	if _, err := transfer(transferSpec); !errors.Is(err, ErrVMDataDiskTransferAttached) {
		t.Fatalf("transfer of an attached disk returned %v", err)
	}
	if err := changeConnection(false); err != nil {
		t.Fatal(err)
	}
	transferSpec.SourceRevision = vm.Revision()
	record, err := planDataDiskTransfer(vm, target, transferSpec)
	if err != nil {
		t.Fatal(err)
	}
	pending := filepath.Join(DefinitionsDir, activeDataDiskTransfers)
	receipts := filepath.Join(DefinitionsDir, dataDiskTransferReceipts)
	t.Cleanup(func() {
		_ = os.Remove(filepath.Join(pending, transferSpec.pendingName()))
		_ = os.Remove(filepath.Join(receipts, transferSpec.OperationID+".json"))
	})
	if err := WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		from, to, err := openDataDiskTransferDirectories(ctx, "/var/lib", record, false)
		if err != nil {
			return err
		}
		defer from.close()
		defer to.close()
		record.Stamp, err = verifyDataDiskTransferSource(record, from, to)
		if err != nil {
			return err
		}
		for _, path := range []string{pending, receipts} {
			if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
		}
		if err := writePrivateJobRecord(pending, transferSpec.pendingName(), record); err != nil {
			return err
		}
		if err := moveDataDiskTransferImage(record, from, to); err != nil {
			return err
		}
		released, err := releaseVMDataDisk(vm, record.Source, record.Spec.OperationID)
		if err != nil {
			return err
		}
		return CommitEdit(DefinitionsDir, released)
	}); err != nil {
		t.Fatal(err)
	}
	for _, machine := range []string{vm.ID, target.ID} {
		if _, err := ChangePower(ctx, machine, PowerStart); !errors.Is(err, ErrVMStorageMoveInProgress) {
			t.Fatalf("start of %s during interrupted disk transfer returned %v", machine, err)
		}
	}
	revision, err := transfer(transferSpec)
	if err != nil || revision != record.TargetAfter {
		t.Fatalf("resume transferred disk: %s %v", revision, err)
	}
	if replay, err := transfer(transferSpec); err != nil || replay != revision {
		t.Fatalf("repeat transferred disk: %s %v", replay, err)
	}
	updated, err := Load(DefinitionsDir, target.ID)
	if err != nil || updated.DataDisks[0] != record.Target || !updated.DataDiskController {
		t.Fatalf("target did not acquire the disk: %v", err)
	}
	released, err := Load(DefinitionsDir, vm.ID)
	if err != nil || released.DataDisks != (VMDataDisks{}) {
		t.Fatalf("source still owns the transferred disk: %v", err)
	}
	targetPath := filepath.Join(mounts[destination], ".bbhyper-vm-data-disks",
		record.Target.mountedLocation().directory(updated.ID), record.Target.fileName())
	newInfo, err := os.Stat(targetPath)
	if err != nil || !os.SameFile(original, newInfo) || strings.Fields(run("sha256sum", targetPath))[0] != transferHash ||
		!strings.Contains(run("qemu-img", "snapshot", "-l", targetPath), "before-transfer") {
		t.Fatalf("transfer did not preserve the original image, bytes and snapshot: %v", err)
	}
	if err := Start(ctx, target.ID); err != nil {
		t.Log(run("journalctl", "--no-pager", "-u", targetUnit))
		t.Fatal(err)
	}
	if state, err := observeLiveDataDisk(ctx, SocketPath(target.ID), record.Target); err != nil || !state.attached {
		t.Fatalf("destination did not attach the transferred image: %+v %v", state, err)
	}
	removeSpec := VMDataDiskRemovalSpec{
		VMDataDiskRemoval: VMDataDiskRemoval{DiskID: record.Target.ID, ConfirmName: updated.Name},
		VMID:              updated.ID, Revision: updated.Revision(), OperationID: NewID(),
	}
	removeDisk := func(spec VMDataDiskRemovalSpec) error {
		t.Helper()
		return WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
			_, err := RemoveVMDataDisk(ctx, DefinitionsDir, spec, PowerState)
			return err
		})
	}
	if err := removeDisk(removeSpec); !errors.Is(err, ErrDataDiskRemovalActive) {
		t.Fatalf("removing a disk from a running VM returned %v", err)
	}
	run("systemctl", "stop", targetUnit)
	t.Log("BBHYPER_VM_DATA_DISK_TRANSFERRED Both VMs stayed fenced during interrupted handoff and the destination booted with the original disk and snapshot")

	beforeRejectedRemoval := strings.Fields(run("sha256sum", targetPath))[0]
	if err := removeDisk(removeSpec); !errors.Is(err, ErrDataDiskRemovalConnected) {
		t.Fatalf("removing a connected disk returned %v", err)
	}
	if err := WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		var err error
		updated, err = SetVMDataDiskConnection(ctx, DefinitionsDir, "/var/lib", updated, record.Target.ID, NewID(), "stopped", false)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	removeSpec.Revision = updated.Revision()
	wrong := removeSpec
	wrong.ConfirmName = vm.Name
	if err := removeDisk(wrong); !errors.Is(err, ErrDataDiskRemovalConflict) {
		t.Fatalf("removing a disk with the wrong VM approval returned %v", err)
	}
	protected := updated
	protected.Protection.Delete = true
	protectedSpec := removeSpec
	protectedSpec.Revision = protected.Revision()
	if err := CommitEdit(DefinitionsDir, protected); err != nil {
		t.Fatal(err)
	}
	if err := removeDisk(protectedSpec); !errors.Is(err, ErrDataDiskRemovalProtected) {
		t.Fatalf("removing a disk from a protected VM returned %v", err)
	}
	if err := CommitEdit(DefinitionsDir, updated); err != nil {
		t.Fatal(err)
	}
	if err := removeDisk(removeSpec); !errors.Is(err, ErrDataDiskRemovalSnapshots) {
		t.Fatalf("removing a disk with an internal snapshot returned %v", err)
	}
	if got := strings.Fields(run("sha256sum", targetPath))[0]; got != beforeRejectedRemoval {
		t.Fatal("a rejected removal changed the disk image")
	}
	run("qemu-img", "snapshot", "-d", "before-transfer", targetPath)
	systemBefore := strings.Fields(run("sha256sum", targetSystem))[0]
	removal, err := planDataDiskRemoval(updated, removeSpec)
	if err != nil {
		t.Fatal(err)
	}
	removalReceipts := filepath.Join(DefinitionsDir, dataDiskRemovalReceipts)
	removalName := dataDiskRemovalName(updated.ID)
	t.Cleanup(func() {
		_ = os.Remove(filepath.Join(DefinitionsDir, removalName))
		_ = os.Remove(filepath.Join(removalReceipts, removeSpec.OperationID+".json"))
	})
	if err := WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		location, err := openManagedDataDiskDirectory(ctx, "/var/lib", updated.ID, removal.Disk, false)
		if err != nil {
			return err
		}
		defer location.close()
		removal.Stamp, err = inspectDataDiskForRemoval(ctx, location.directory, removal.Disk)
		if err != nil {
			return err
		}
		if err := os.Mkdir(removalReceipts, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if err := writePrivateJobRecord(DefinitionsDir, removalName, removal); err != nil {
			return err
		}
		staged, err := stageDataDiskRemoval(location.directory, removal, false)
		if err != nil {
			return err
		}
		return staged.Close()
	}); err != nil {
		t.Fatal(err)
	}
	stagedPath := filepath.Join(filepath.Dir(targetPath), removal.stagedName())
	originalStagedPath := stagedPath + ".original"
	if err := os.Rename(stagedPath, originalStagedPath); err != nil {
		t.Fatal(err)
	}
	run("cp", "--preserve=mode,xattr", originalStagedPath, stagedPath)
	if err := removeDisk(removeSpec); !errors.Is(err, ErrDataDiskRemovalPending) || !errors.Is(err, ErrDataDiskRemovalConflict) {
		t.Fatalf("removing a replacement inode returned %v", err)
	}
	if _, err := os.Stat(stagedPath); err != nil {
		t.Fatalf("a substituted file was removed: %v", err)
	}
	if _, err := ChangePower(ctx, updated.ID, PowerStart); !errors.Is(err, ErrVMStorageMoveInProgress) {
		t.Fatalf("start while disk removal was awaiting recovery returned %v", err)
	}
	if err := os.Remove(stagedPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(originalStagedPath, stagedPath); err != nil {
		t.Fatal(err)
	}
	if err := removeDisk(removeSpec); err != nil {
		t.Fatal(err)
	}
	if err := removeDisk(removeSpec); err != nil {
		t.Fatalf("removal receipt was not replayed: %v", err)
	}
	afterRemoval, err := Load(DefinitionsDir, updated.ID)
	if err != nil || afterRemoval.DataDisks != (VMDataDisks{}) || afterRemoval.Revision() != removal.After {
		t.Fatalf("the removal did not release the correct slot: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(targetPath)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the empty managed datastore directory was not removed: %v", err)
	}
	if got := strings.Fields(run("sha256sum", targetSystem))[0]; got != systemBefore {
		t.Fatal("removing the data disk changed the system disk")
	}
	if err := Start(ctx, updated.ID); err != nil {
		t.Log(run("journalctl", "--no-pager", "-u", targetUnit))
		t.Fatal(err)
	}
	run("systemctl", "stop", targetUnit)
	t.Log("BBHYPER_VM_DATA_DISK_REMOVED The approved disk was removed after resume; a substituted image and the system disk were preserved")

	systemPath := diskPath("")
	run("qemu-img", "bitmap", "--add", systemPath, stale)
	run("qemu-img", "bitmap", "--add", systemPath, healthy)
	abandonResizeBitmaps(t, ctx, systemPath, stale, healthy)
	startReleased := func() {
		t.Helper()
		if err := Start(ctx, released.ID); err != nil {
			t.Log(run("journalctl", "--no-pager", "-u", unit))
			t.Fatal(err)
		}
	}
	resizeSystem := func() error {
		return WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
			return ResizeSystemDisk(ctx, released, 2)
		})
	}
	startReleased()
	if err := resizeSystem(); !errors.Is(err, ErrDiskResizeExternalBitmap) {
		t.Fatalf("online system disk growth did not report the external bitmap: %v", err)
	}
	stopCleanly()
	if !strings.Contains(run("qemu-img", "info", "--output=json", systemPath), stale) {
		t.Fatal("blocked system disk growth removed a managed bitmap")
	}
	run("qemu-img", "bitmap", "--remove", systemPath, healthy)
	run("qemu-img", "bitmap", "--add", systemPath, healthy)
	startReleased()
	if err := resizeSystem(); err != nil {
		t.Fatalf("grow the running system disk with an inconsistent bitmap: %v", err)
	}
	stopCleanly()
	systemInfo := run("qemu-img", "info", "--output=json", systemPath)
	if !strings.Contains(systemInfo, healthy) || strings.Contains(systemInfo, stale) {
		t.Fatal("system disk growth did not preserve the healthy bitmap and remove the abandoned one")
	}
	t.Log("BBHYPER_VM_SYSTEM_DISK_RESIZE_BITMAPS Online system disk growth rejected an inconsistent external bitmap and preserved a healthy one")
}

func abandonResizeBitmaps(t *testing.T, ctx context.Context, path string, names ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "qemu-io", "-f", "qcow2", path)
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()
	for {
		output, err := exec.CommandContext(ctx, "qemu-img", "info", "--output=json", "-U", path).Output()
		var image diskImage
		if err == nil && json.Unmarshal(output, &image) == nil {
			abandoned := 0
			for _, bitmap := range image.FormatSpecific.Data.Bitmaps {
				if slices.Contains(names, bitmap.Name) && slices.Contains(bitmap.Flags, "in-use") {
					abandoned++
				}
			}
			if abandoned == len(names) {
				if err := cmd.Process.Kill(); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("QEMU did not mark bitmaps %v in use before the forced stop", names)
		case <-ticker.C:
		}
	}
}
