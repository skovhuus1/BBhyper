package compute

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"virtualization-platform/backup-engine"
)

func TestNativeChunkedBackupDiskRestore(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_DISK_IMPORT") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable Linux node with QEMU and Bubblewrap")
	}
	ctx := t.Context()
	directory := t.TempDir()
	path := filepath.Join(directory, "repository")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := backup.Initialize(path); err != nil {
		t.Fatal(err)
	}
	repository, err := backup.OpenRepository(path)
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()

	disk := make([]byte, 3*backup.DiskChunkBytes+512)
	copy(disk[backup.DiskChunkBytes:], []byte("prior disk contents"))
	disk[len(disk)-1] = 'x'
	vmID, pointID := NewID(), NewID()
	stage, err := repository.Begin(pointID)
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()
	entry, err := stage.WriteChunkedDisk(ctx, vmID, uint64(len(disk)), bytes.NewReader(disk), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stage.Seal(backup.Manifest{
		Version: backup.ChunkedVersion, ID: pointID, VMID: vmID, CreatedAt: time.Now().UTC(),
		Definition: []byte("{}"), VirtualBytes: uint64(len(disk)), Files: []backup.File{entry},
	}); err != nil {
		t.Fatal(err)
	}
	if err := stage.Publish(); err != nil {
		t.Fatal(err)
	}
	point, err := repository.OpenPoint(pointID)
	if err != nil {
		t.Fatal(err)
	}
	defer point.Close()

	restored := filepath.Join(directory, "restored.qcow2")
	receipt, err := RestoreLocalBackupDisk(ctx, point, restored)
	if err != nil || receipt.VirtualBytes != uint64(len(disk)) {
		t.Fatalf("restore chunked disk: %+v, %v", receipt, err)
	}
	original := filepath.Join(directory, "original.raw")
	if err := os.WriteFile(original, disk, 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"compare", "-f", "raw", "-F", "qcow2", original, restored}
	if output, err := exec.CommandContext(ctx, imageTool, args...).CombinedOutput(); err != nil {
		t.Fatalf("compare restored chunked disk: %s (%v)", output, err)
	}
	if _, err := RestoreLocalBackupDisk(ctx, point, restored); !errors.Is(err, os.ErrExist) {
		t.Fatalf("restore to existing disk returned %v", err)
	}
	if err := point.Verify(ctx); err != nil {
		t.Fatalf("restore changed backup integrity: %v", err)
	}
}
