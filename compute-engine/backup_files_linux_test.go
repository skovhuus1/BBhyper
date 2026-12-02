package compute

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"virtualization-platform/backup-engine"
)

func TestNativeBackupFileRecovery(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_BACKUP_FILES") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable Debian system with guestfish and Bubblewrap")
	}
	work := t.TempDir()
	tree := filepath.Join(work, "tree")
	repositoryPath := filepath.Join(work, "repository")
	documents := filepath.Join(tree, "documents")
	for _, dir := range []string{tree, repositoryPath, documents} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	name := "notat æ\n2026.bin"
	data := []byte{0, 0xff, 1, 0, 'B', 'B', 'H', '\r', '\n'}
	if err := os.WriteFile(filepath.Join(documents, name), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(documents, "empty"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(name, filepath.Join(documents, "link")); err != nil {
		t.Fatal(err)
	}
	raw := filepath.Join(work, "source.raw")
	file, err := os.OpenFile(raw, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	err = file.Truncate(48 << 20)
	file.Close()
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if output, err := exec.CommandContext(ctx, "/usr/sbin/mkfs.ext4", "-F", "-q", "-d", tree, raw).CombinedOutput(); err != nil {
		t.Fatalf("format source disk: %v: %s", err, output)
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
	stage, err := repository.Begin(pointID)
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()
	disk, err := ConvertDisk(ctx, raw, "raw", stage.DiskPath())
	if err != nil {
		t.Fatal(err)
	}
	entry, err := stage.Fingerprint(ctx, backup.DiskName)
	if err != nil {
		t.Fatal(err)
	}
	vm := Definition{Version: Version, ID: NewID(), Name: "Recovery fixture", VCPUs: 1, MemoryMiB: 384, DiskGiB: 1}
	definition, err := json.Marshal(vm)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stage.Seal(backup.Manifest{
		Version: backup.Version, ID: pointID, VMID: vm.ID, CreatedAt: time.Now().UTC(),
		Definition: definition, VirtualBytes: disk.VirtualBytes, Files: []backup.File{entry},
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
	filesystems, err := ListBackupFilesystems(ctx, point)
	if err != nil || len(filesystems) != 1 || filesystems[0].Type != "ext4" {
		t.Fatalf("guest filesystem discovery: %+v, %v", filesystems, err)
	}
	device := filesystems[0].Device
	entries, err := ListBackupDirectory(ctx, point, device, "/documents")
	expected := []BackupDirectoryEntry{{Name: "empty"}, {Name: "link"}, {Name: name}}
	if err != nil || !reflect.DeepEqual(entries, expected) {
		t.Fatalf("guest directory listing: %+v, %v", entries, err)
	}
	target := filepath.Join(work, "restored.bin")
	receipt, err := RestoreLocalBackupFile(ctx, point, device, "/documents/"+name, target)
	if err != nil || receipt.Bytes != int64(len(data)) || receipt.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
		t.Fatalf("file recovery: %+v, %v", receipt, err)
	}
	if recovered, err := os.ReadFile(target); err != nil || !bytes.Equal(recovered, data) {
		t.Fatalf("recovered bytes differ: %x, %v", recovered, err)
	}
	if _, err := RestoreLocalBackupFile(ctx, point, device, "/documents/empty", target); !errors.Is(err, os.ErrExist) {
		t.Fatalf("file recovery did not protect an occupied destination: %v", err)
	}
	failedTarget := filepath.Join(work, "rejected")
	if _, err := RestoreLocalBackupFile(ctx, point, device, "/documents/link", failedTarget); err == nil {
		t.Fatal("a symbolic link was recovered as a file")
	}
	if _, err := os.Stat(failedTarget); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a rejected target was published: %v", err)
	}
	if err := point.Verify(ctx); err != nil {
		t.Fatalf("file recovery changed the backup: %v", err)
	}
}
