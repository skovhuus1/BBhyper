//go:build linux

package compute

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeReconstructVMFromLocalRecoveryDisk(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_RECOVERY_DISKS") != "1" {
		t.Skip("requires QEMU, binutils and bubblewrap on Linux")
	}
	definitions, states, runtime := t.TempDir(), t.TempDir(), t.TempDir()
	source := RecoverySystemDisk{VMID: NewID()}
	sourceDirectory := filepath.Join(states, "bbhyper-guest-"+source.VMID)
	if err := os.Mkdir(sourceDirectory, 0700); err != nil {
		t.Fatal(err)
	}
	disk := filepath.Join(sourceDirectory, "disk.qcow2")
	media := t.TempDir()
	raw := filepath.Join(media, "source.raw")
	buildGuestBoot(t, raw)
	const capacity = 12 << 20
	if err := os.Truncate(raw, capacity); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.CommandContext(t.Context(), imageTool, "convert", "-f", "raw", "-O", "qcow2", raw, disk).CombinedOutput(); err != nil {
		t.Fatalf("create recovery source: %v: %s", err, output)
	}
	if err := os.Chmod(disk, 0600); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("BBHYPER_TEST_RECOVERY_DISKS_OWNER") == "1" {
		if os.Geteuid() != 0 {
			t.Fatal("the DynamicUser disk fixture requires root")
		}
		// systemd's DynamicUser state survives removal of the guest definition.
		if err := os.Chown(disk, 61715, 61715); err != nil {
			t.Fatal(err)
		}
	}
	original, err := os.ReadFile(disk)
	if err != nil {
		t.Fatal(err)
	}
	vm := Definition{Version: Version, ID: NewID(), Name: "Reconstructed guest", VCPUs: 1, MemoryMiB: 192, DiskBus: DiskBusSATA}
	guestRuntime := filepath.Join(runtime, "bbhyper-guest-"+source.VMID)
	if err := os.Mkdir(guestRuntime, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := reconstructVM(t.Context(), vm, source, definitions, states, runtime); !errors.Is(err, ErrRecoverySourceMissing) {
		t.Fatalf("a source VM with runtime state was accepted: %v", err)
	}
	if err := os.Remove(guestRuntime); err != nil {
		t.Fatal(err)
	}

	findSource := func() RecoveryDisk {
		t.Helper()
		found, err := collectRecoveryDisks(t.Context(), definitions, states, runtime, nil)
		if err != nil || len(found) != 1 || !ValidMediaDigest(found[0].Revision) {
			t.Fatalf("scan the retained disk: %+v, %v", found, err)
		}
		return found[0]
	}
	scanned := findSource()
	source.ExpectedRevision, source.ExpectedBytes = scanned.Revision, scanned.SizeBytes
	changed := time.Now().Add(-time.Hour)
	if err := os.Chtimes(disk, changed, changed); err != nil {
		t.Fatal(err)
	}
	if _, err := reconstructVM(t.Context(), vm, source, definitions, states, runtime); !errors.Is(err, ErrImportChanged) {
		t.Fatalf("reconstruction accepted a stale disk revision: %v", err)
	}
	source.ExpectedRevision = findSource().Revision
	source.ExpectedBytes++
	if _, err := reconstructVM(t.Context(), vm, source, definitions, states, runtime); !errors.Is(err, ErrImportChanged) {
		t.Fatalf("reconstruction accepted a different capacity: %v", err)
	}
	source.ExpectedBytes--
	machine, err := reconstructVM(t.Context(), vm, source, definitions, states, runtime)
	if err != nil {
		t.Fatal(err)
	}
	result, err := Load(definitions, vm.ID)
	if err != nil || result != machine || machine.SystemDiskBytes() != capacity || machine.HasConnectedNetworkAdapters() ||
		machine.ImportedDisk.SourceFormat != "qcow2" || machine.ID == source.VMID {
		t.Fatalf("unexpected reconstructed VM: %+v, %v", result, err)
	}
	if _, err := Load(definitions, source.VMID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reconstruction created or changed the source VM definition: %v", err)
	}
	guestState := filepath.Join(states, "private", "bbhyper-guest-"+machine.ID)
	if output, err := exec.CommandContext(t.Context(), imageTool, "compare", "-f", "qcow2", "-F", "qcow2",
		disk, filepath.Join(guestState, "disk.qcow2")).CombinedOutput(); err != nil {
		t.Fatalf("compare recovery copy: %v: %s", err, output)
	}
	after, err := os.ReadFile(disk)
	if err != nil || !bytes.Equal(original, after) || findSource().Revision != source.ExpectedRevision {
		t.Fatalf("the recovery source changed: %v", err)
	}
	if err := os.Rename(sourceDirectory, sourceDirectory+".unavailable"); err != nil {
		t.Fatal(err)
	}
	if repeated, err := reconstructVM(t.Context(), vm, source, definitions, states, runtime); err != nil || repeated != machine {
		t.Fatalf("replayed reconstruction: %+v, %v", repeated, err)
	}
	vm.Name = "A different request"
	if _, err := reconstructVM(t.Context(), vm, source, definitions, states, runtime); !errors.Is(err, ErrImportConflict) {
		t.Fatalf("a different recovery operation reused the VM ID: %v", err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	stopped := make(chan error, 1)
	go func() { stopped <- launch(ctx, machine, guestState, runtime, media, "tcg") }()
	defer func() { cancel(); <-stopped }()
	socket := filepath.Join(runtime, "qmp.sock")
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		status, err := State(ctx, socket)
		if err == nil && status.Running {
			break
		}
		select {
		case err := <-stopped:
			stopped <- err
			t.Fatalf("reconstructed VM exited before boot: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
	awaitGuestSerial(t, ctx, serialSocketForMonitor(socket))
	t.Log("BBHYPER_RECOVERY_LOCAL_BOOT_OK Booted a stopped, disconnected VM from a verified independent disk copy")
}
