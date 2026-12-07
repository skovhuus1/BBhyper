package compute

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"virtualization-platform/backup-engine"
)

func TestNativeVMBackup(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_VM_BACKUP_DISPOSABLE") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable BBHyper node with QEMU and systemd")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	definitions, storage, media, archive := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	raw := filepath.Join(media, "guest.raw")
	buildGuestBoot(t, raw)
	if err := os.Truncate(raw, 12<<20); err != nil {
		t.Fatal(err)
	}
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

	provision := func(t *testing.T, firmware GuestFirmware) Definition {
		t.Helper()
		vm := Definition{Version: Version, ID: NewID(), Name: "Guest before backup", VCPUs: 1, MemoryMiB: 384,
			DiskGiB: 1, DiskBus: DiskBusSATA, GuestFirmware: firmware}
		guest, err := importLocalVM(ctx, vm, raw, "raw", definitions, storage, "")
		if err != nil {
			t.Fatal(err)
		}
		return guest
	}
	state := func(id string) string { return filepath.Join(storage, "private", "bbhyper-guest-"+id) }
	original := provision(t, GuestFirmware{})
	pointID := NewID()
	_, stop := startBackupTestVM(t, ctx, original, state(original.ID), media)
	if _, err := backupLocalVM(ctx, repository, original.ID, pointID, definitions, storage); !errors.Is(err, ErrPowerState) {
		t.Fatalf("a running VM was accepted for cold backup: %v", err)
	}
	stop()
	data := VMDataDisk{ID: NewID(), Slot: 2, SizeGiB: 1}
	original.DataDiskController = true
	original, err = attachLocalVMDataDisk(ctx, definitions, storage, "", original, data, "stopped")
	if err != nil {
		t.Fatal(err)
	}
	dataPath := filepath.Join(state(original.ID), data.fileName())
	if output, err := exec.CommandContext(ctx, "/usr/bin/qemu-io", "-f", "qcow2", "-c", "write -P 90 0 512", dataPath).CombinedOutput(); err != nil {
		t.Fatalf("seed the managed data disk: %v: %s", err, output)
	}
	if list, err := repository.List(); err != nil || len(list) != 0 {
		t.Fatalf("a rejected backup was published: %d points, %v", len(list), err)
	}
	simulated, err := repository.Begin(pointID)
	if err != nil {
		t.Fatal(err)
	}
	parallel, busyErr := repository.Begin(NewID())
	if parallel != nil {
		parallel.Close()
	}
	list, listErr := repository.List()
	simulated.Close()
	if !errors.Is(busyErr, backup.ErrBusy) || listErr != nil || len(list) != 0 {
		t.Fatalf("a staged write was visible or failed to exclude a second writer: %v, %v, %d", busyErr, listErr, len(list))
	}
	backupPoint, err := backupLocalVM(ctx, repository, original.ID, pointID, definitions, storage)
	if err != nil {
		t.Fatal(err)
	}
	if repeated, err := backupLocalVM(ctx, repository, original.ID, pointID, definitions, storage); err != nil || repeated.SHA256 != backupPoint.SHA256 {
		t.Fatalf("a retry replaced the existing backup: %+v, %v", repeated, err)
	}
	interrupted, stopInterrupted := context.WithCancel(ctx)
	stopInterrupted()
	if _, err := backupLocalVM(interrupted, repository, original.ID, NewID(), definitions, storage); !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted backup: %v", err)
	}
	if list, err := repository.List(); err != nil || len(list) != 1 || list[0].SHA256 != backupPoint.SHA256 {
		t.Fatalf("an interrupted backup affected an existing point: %d points, %v", len(list), err)
	}
	expected := backupRestorePoint(t, repository, pointID)
	if !backupDataDisksMatch(original.DataDisks, expected.Manifest.Files) {
		t.Fatal("the recovery point did not include the new data disk")
	}
	if err := expected.Verify(ctx); err != nil {
		t.Fatal(err)
	}
	diskDestination := t.TempDir()
	standalone := filepath.Join(diskDestination, "recovered.qcow2")
	disk, err := RestoreLocalBackupDisk(ctx, expected, standalone)
	if err != nil || disk.Format != "qcow2" || disk.VirtualBytes != original.SystemDiskBytes() {
		t.Fatalf("standalone disk restore: %+v, %v", disk, err)
	}
	if _, err := RestoreLocalBackupDisk(ctx, expected, standalone); !errors.Is(err, os.ErrExist) {
		t.Fatalf("standalone disk restore should preserve an occupied destination: %v", err)
	}
	if output, err := exec.CommandContext(ctx, imageTool, "compare", "-f", "raw", "-F", "qcow2", raw, standalone).CombinedOutput(); err != nil {
		t.Fatalf("standalone restored disk differs from the original: %v: %s", err, output)
	}
	cancelledDisk := filepath.Join(diskDestination, "cancelled.qcow2")
	if _, err := RestoreLocalBackupDisk(interrupted, expected, cancelledDisk); !errors.Is(err, context.Canceled) {
		t.Fatalf("standalone disk restore accepted a cancelled context: %v", err)
	}
	if _, err := os.Lstat(cancelledDisk); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("standalone disk restore left an incomplete file: %v", err)
	}
	// An integrity failure detected after conversion must still prevent publication.
	source, sourceInfo, err := openImportDisk(filepath.Join(archive, pointID, backup.DiskName))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	input := diskConverterInput(source, sourceInfo)
	input.checkBeforePublish = func() error { return backup.ErrIntegrity }
	rejectedDisk := filepath.Join(diskDestination, "rejected.qcow2")
	if _, err := convertOpenDisk(ctx, input, disk.VirtualBytes, rejectedDisk); !errors.Is(err, backup.ErrIntegrity) {
		t.Fatalf("disk conversion ignored the final verification error: %v", err)
	}
	if _, err := os.Lstat(rejectedDisk); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("disk conversion published a rejected output: %v", err)
	}
	if _, err := restoreLocalVMBackup(ctx, expected, BackupRestoreOptions{VMID: original.ID}, definitions, storage, ""); err == nil {
		t.Fatal("restore accepted the source VM identifier")
	}
	restore := BackupRestoreOptions{VMID: NewID(), Name: "Recovered guest"}
	guest, err := restoreLocalVMBackup(ctx, expected, restore, definitions, storage, "")
	if err != nil || guest.SystemDiskBytes() != original.SystemDiskBytes() || guest.NetworkVLAN != 0 ||
		guest.Name != restore.Name || guest.DiskBus != original.DiskBus {
		t.Fatalf("unexpected restored VM: %+v, %v", guest, err)
	}
	if actual, err := restoreLocalVMBackup(ctx, expected, restore, definitions, storage, ""); err != nil || actual != guest {
		t.Fatalf("restore retry: %+v, %v", actual, err)
	}
	restoredData := guest.DataDisks[data.Slot-1]
	if !guest.DataDiskController || restoredData.ID == data.ID || restoredData.Slot != data.Slot || restoredData.SizeGiB != data.SizeGiB {
		t.Fatalf("the restored VM lost its data disk configuration: %+v", restoredData)
	}
	output, err := exec.CommandContext(ctx, imageTool, "compare", "-f", "qcow2", "-F", "qcow2",
		dataPath, filepath.Join(state(guest.ID), restoredData.fileName())).CombinedOutput()
	if err != nil {
		t.Fatalf("the restored data disk differed from the original: %v: %s", err, output)
	}
	for _, id := range []string{original.ID, guest.ID} {
		if output, err := exec.CommandContext(ctx, imageTool, "compare", "-f", "raw", "-F", "qcow2",
			raw, filepath.Join(state(id), backup.DiskName)).CombinedOutput(); err != nil {
			t.Fatalf("system disk %s differs from the original: %v: %s", id, err, output)
		}
	}
	socket, stopRestored := startBackupTestVM(t, ctx, guest, state(guest.ID), media)
	awaitGuestSerial(t, ctx, serialSocketForMonitor(socket))
	if observed, err := observeLiveDataDisk(ctx, socket, restoredData); err != nil || !observed.attached {
		t.Fatalf("VM startup did not reattach the restored data disk: %+v, %v", observed, err)
	}
	stopRestored()

	for _, name := range []string{data.fileName(), backup.DiskName, "manifest.json"} {
		file, err := os.OpenFile(filepath.Join(archive, pointID, name), os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		var originalByte [1]byte
		if _, err := file.ReadAt(originalByte[:], 0); err != nil {
			file.Close()
			t.Fatal(err)
		}
		if _, err := file.WriteAt([]byte{0}, 0); err != nil {
			file.Close()
			t.Fatal(err)
		}
		file.Close()
		if name == data.fileName() {
			badVM := NewID()
			if _, err := restoreLocalVMBackup(ctx, expected, BackupRestoreOptions{VMID: badVM}, definitions, storage, ""); !errors.Is(err, backup.ErrIntegrity) {
				t.Fatalf("restore accepted a damaged data disk: %v", err)
			}
			if _, err := Load(definitions, badVM); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("a damaged data disk left a published VM: %v", err)
			}
			file, err := os.OpenFile(filepath.Join(archive, pointID, name), os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, err = file.WriteAt(originalByte[:], 0)
			if closeErr := file.Close(); err != nil || closeErr != nil {
				t.Fatal(errors.Join(err, closeErr))
			}
		} else if name == backup.DiskName {
			if err := expected.Verify(ctx); !errors.Is(err, backup.ErrIntegrity) {
				t.Fatalf("a damaged backup disk passed verification: %v", err)
			}
			damagedDisk := filepath.Join(diskDestination, "damaged.qcow2")
			if _, err := RestoreLocalBackupDisk(ctx, expected, damagedDisk); !errors.Is(err, backup.ErrIntegrity) {
				t.Fatalf("standalone disk restore accepted a damaged disk: %v", err)
			}
			if _, err := os.Lstat(damagedDisk); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("standalone disk restore published a damaged disk: %v", err)
			}
			badVM := NewID()
			if _, err := restoreLocalVMBackup(ctx, expected, BackupRestoreOptions{VMID: badVM}, definitions, storage, ""); !errors.Is(err, backup.ErrIntegrity) {
				t.Fatalf("a damaged backup disk passed restore: %v", err)
			}
			if _, err := Load(definitions, badVM); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("a damaged recovery point published a VM: %v", err)
			}
		} else if read, err := repository.OpenPoint(pointID); !errors.Is(err, backup.ErrIntegrity) {
			if read != nil {
				read.Close()
			}
			t.Fatalf("a damaged backup manifest passed verification: %v", err)
		}
	}

	t.Run("preserve EFI and TPM bytes", func(t *testing.T) {
		firmware := GuestFirmware{Mode: FirmwareUEFI, TPM2: true}
		if !AvailableGuestFirmware().Supports(firmware) {
			t.Skip("requires OVMF and swtpm on the disposable node")
		}
		fixture := provision(t, firmware)
		_, stopFirmware := startBackupTestVM(t, ctx, fixture, state(fixture.ID), media)
		stopFirmware()
		id := NewID()
		result, err := backupLocalVM(ctx, repository, fixture.ID, id, definitions, storage)
		if err != nil {
			t.Fatal(err)
		}
		point := backupRestorePoint(t, repository, id)
		restored, err := restoreLocalVMBackup(ctx, point, BackupRestoreOptions{VMID: NewID()}, definitions, storage, "")
		if err != nil || restored.GuestFirmware != firmware {
			t.Fatalf("firmware restore: %+v, %v", restored, err)
		}
		firmwareFiles := 0
		for _, file := range result.Manifest.Files {
			if file.Name == backup.DiskName {
				continue
			}
			first, err := os.ReadFile(filepath.Join(state(fixture.ID), file.Name))
			if err != nil {
				t.Fatal(err)
			}
			second, err := os.ReadFile(filepath.Join(state(restored.ID), file.Name))
			if err != nil || !bytes.Equal(first, second) {
				t.Fatalf("restored firmware file %s differs from the source: %v", file.Name, err)
			}
			if file.Bytes > 0 {
				firmwareFiles++
			}
		}
		if firmwareFiles < 2 {
			t.Fatal("the test must contain EFI variables and persistent TPM state")
		}
	})
	t.Log("BBHyper restored a verified disk, booted the restored guest and rejected corrupted data.")
}

func backupRestorePoint(t *testing.T, repository *backup.Repository, id string) *backup.Point {
	t.Helper()
	point, err := repository.OpenPoint(id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(point.Close)
	return point
}

func startBackupTestVM(t *testing.T, ctx context.Context, vm Definition, state, media string) (string, func()) {
	t.Helper()
	socket := SocketPath(vm.ID)
	runtime := filepath.Dir(socket)
	if err := os.Mkdir(runtime, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(runtime) })
	child, cancel := context.WithCancel(ctx)
	finished := make(chan struct{})
	var result error
	go func() {
		result = launch(child, vm, state, runtime, media, "tcg")
		close(finished)
	}()
	stop := sync.OnceFunc(func() { cancel(); <-finished })
	t.Cleanup(stop)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if status, err := State(ctx, socket); err == nil && status.Running {
			return socket, stop
		}
		select {
		case <-finished:
			if result == nil {
				result = io.ErrUnexpectedEOF
			}
			t.Fatalf("guest exited: %v", result)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
}
