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

func TestNativeXVAImport(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_VM_IMPORT_DISPOSABLE") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable Debian node with the BBHyper VM import unit")
	}
	if !VMImportReady() {
		t.Fatal("VM import unit, import directory and disk tools are required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	media := t.TempDir()
	rawPath := filepath.Join(media, "source.raw")
	buildGuestBoot(t, rawPath)
	const capacity = 3*xvaChunkSize + 512
	raw := make([]byte, capacity)
	boot, err := os.ReadFile(rawPath)
	if err != nil {
		t.Fatal(err)
	}
	copy(raw, boot)
	copy(raw[2*xvaChunkSize:], "Data after a sparse range")
	copy(raw[3*xvaChunkSize:], "Last sector")
	if err := os.WriteFile(rawPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	archive := xvaTestArchive(t, xvaTestMetadata(capacity, "bios"), raw, "xva.zst", false)
	name := NewID() + ".xva.zst"
	path := filepath.Join(DiskImportInbox, name)
	if err := os.WriteFile(path, archive, 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(path) })
	preview, err := PreviewDiskImport(ctx, name)
	if err != nil || preview.VirtualBytes != capacity || preview.Suggested.SourceNetwork != "Source LAN" ||
		preview.Suggested.GuestFirmware != (GuestFirmware{}) {
		t.Fatalf("unexpected preview: %+v, %v", preview, err)
	}
	spec := VMImportSpec{Name: "XVA test guest", VCPUs: 1, MemoryMiB: 384, DiskBus: DiskBusSATA, Source: preview}
	wait := func(id string) VMImportStatus {
		t.Helper()
		ticker := time.NewTicker(400 * time.Millisecond)
		defer ticker.Stop()
		for {
			status, err := DispatchVMImport(ctx, id, spec)
			if err != nil {
				t.Fatal(err)
			}
			if status.State != "pending" {
				return status
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-ticker.C:
			}
		}
	}
	id := NewID()
	if result := wait(id); result.State != "completed" || result.VMID != id {
		t.Fatalf("systemd import failed: %+v", result)
	}
	guest, err := Load(DefinitionsDir, id)
	if err != nil || guest.ImportedDisk.PackageFormat != "xva" || guest.ImportedDisk.SourceFormat != "raw" {
		t.Fatalf("the new VM lacks a valid XVA import receipt: %+v, %v", guest, err)
	}
	state := filepath.Join("/var/lib/private", "bbhyper-guest-"+id)
	if output, err := exec.CommandContext(ctx, imageTool, "compare", "-f", "raw", "-F", "qcow2",
		rawPath, filepath.Join(state, "disk.qcow2")).CombinedOutput(); err != nil {
		t.Fatalf("imported disk differs from the original: %v: %s", err, output)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, archive) {
		t.Fatalf("source archive changed: %v", err)
	}
	future := time.Now().Add(time.Minute)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
	staleID := NewID()
	if result := wait(staleID); result.State != "failed" || result.ErrorCode != "vm_import_changed" {
		t.Fatalf("a modified archive was accepted: %+v", result)
	}
	if _, err := Load(DefinitionsDir, staleID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a rejected archive published a VM: %v", err)
	}
	if result := wait(id); result.State != "completed" || result.VMID != id {
		t.Fatalf("retry of completed import: %+v", result)
	}

	run := t.TempDir()
	socket := filepath.Join(run, "qmp.sock")
	done := make(chan error, 1)
	go func() { done <- launch(ctx, guest, state, run, media, "tcg") }()
	defer func() { cancel(); <-done }()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if status, err := State(ctx, socket); err == nil && status.Running {
			break
		}
		select {
		case err := <-done:
			done <- err
			t.Fatalf("imported guest exited: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
	awaitGuestSerial(t, ctx, serialSocketForMonitor(socket))
	t.Log("BBHyper imported the XVA through systemd, verified its disk and received the guest boot marker.")
}
