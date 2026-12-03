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

func TestNativeVMImport(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_DISK_IMPORT") != "1" {
		t.Skip("requires Debian with QEMU, binutils and bubblewrap")
	}
	definitions, storage, media := t.TempDir(), t.TempDir(), t.TempDir()
	raw := filepath.Join(media, "source.raw")
	buildGuestBoot(t, raw)
	const capacity = 12 << 20
	if err := os.Truncate(raw, capacity); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(media, "source.vmdk")
	if output, err := exec.CommandContext(t.Context(), imageTool, "convert", "-f", "raw", "-O", "vmdk",
		"-o", "subformat=streamOptimized", raw, source).CombinedOutput(); err != nil {
		t.Fatalf("create VMDK fixture: %v: %s", err, output)
	}
	original, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	vm := Definition{Version: Version, ID: NewID(), Name: "Imported probe", VCPUs: 1, MemoryMiB: 192, DiskBus: DiskBusSATA}
	perform := func(input Definition) (Definition, error) {
		return importLocalVM(t.Context(), input, source, "vmdk", definitions, storage, "")
	}
	machine, err := perform(vm)
	if err != nil {
		t.Fatal(err)
	}
	if machine.SystemDiskBytes() != capacity || machine.ImportedDisk.SourceFormat != "vmdk" || machine.DiskBus != DiskBusSATA {
		t.Fatalf("unexpected imported VM: %+v", machine)
	}
	after, err := os.ReadFile(source)
	if err != nil || !bytes.Equal(original, after) {
		t.Fatalf("the source image changed: %v", err)
	}
	state := filepath.Join(storage, "private", "bbhyper-guest-"+vm.ID)
	disk := filepath.Join(state, "disk.qcow2")
	initial, err := os.Stat(disk)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(source, source+".unavailable"); err != nil {
		t.Fatal(err)
	}
	if repeated, err := perform(vm); err != nil || repeated != machine {
		t.Fatalf("replayed import: %+v, %v", repeated, err)
	}
	if err := os.Remove(filepath.Join(definitions, vm.ID+".json")); err != nil {
		t.Fatal(err)
	}
	different := vm
	different.Name = "Different VM request"
	if _, err := perform(different); err == nil {
		t.Fatal("a different request adopted the prepared disk")
	}
	if recovered, err := perform(vm); err != nil || recovered != machine {
		t.Fatalf("resumed publication: %+v, %v", recovered, err)
	}
	if final, err := os.Stat(disk); err != nil || !os.SameFile(initial, final) {
		t.Fatalf("the operation replaced the prepared disk: %v", err)
	}
	foreign := vm
	foreign.DiskGiB = 1
	if err := validateImportedDisk(state, foreign); err == nil {
		t.Fatal("an unrelated definition was allowed to use the imported state")
	}

	scratch := t.TempDir()
	if err := launch(t.Context(), machine, scratch, scratch, media, "tcg"); err == nil {
		t.Fatal("a missing imported disk was accepted")
	}
	if _, err := os.Lstat(filepath.Join(scratch, "disk.qcow2")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("BBHyper provisioned a blank disk for an imported VM")
	}

	ctx, stop := context.WithTimeout(t.Context(), 45*time.Second)
	defer stop()
	run := t.TempDir()
	socket := filepath.Join(run, "qmp.sock")
	stopped := make(chan error, 1)
	go func() { stopped <- launch(ctx, machine, state, run, media, "tcg") }()
	defer func() { stop(); <-stopped }()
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
			t.Fatalf("VM exited before boot: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
	awaitGuestSerial(t, ctx, serialSocketForMonitor(socket))
	if err := resizeLiveDisk(ctx, socket, systemDiskLocation{file: disk}, machine.SystemDiskBytes(), 1<<30); err != nil {
		t.Fatal(err)
	}
	if err := withMonitor(ctx, socket, func(m *qmp) error {
		return m.call("quit", nil)
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-stopped:
		stopped <- err
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	t.Log("BBHyper booted the imported VMDK through SATA, received the serial marker, and grew the QCOW2 disk.")
}
