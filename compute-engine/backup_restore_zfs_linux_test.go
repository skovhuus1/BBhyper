package compute

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
	"virtualization-platform/storage-engine"
)

func TestNativeChunkedRestoreToZFSWithLimitedLocalSpace(t *testing.T) {
	pool := os.Getenv("BBHYPER_TEST_RESTORE_POOL")
	if pool == "" || os.Geteuid() != 0 {
		t.Skip("requires a disposable node with a dedicated writable OpenZFS test pool")
	}
	ctx := t.Context()
	output, err := exec.CommandContext(ctx, "zpool", "get", "-Hp", "-o", "value", "guid", pool).Output()
	if err != nil {
		t.Fatal(err)
	}
	guid := strings.TrimSpace(string(output))
	root := t.TempDir()
	path := filepath.Join(root, "repository")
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

	raw, err := os.Create(filepath.Join(root, "source.raw"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	vm := Definition{Version: Version, ID: NewID(), Name: "Chunked OpenZFS restore", VCPUs: 1, MemoryMiB: 192, DiskGiB: 1}
	const occupied = 80 << 20
	if _, err := io.CopyN(raw, rand.Reader, occupied); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.WriteAt([]byte("last sector"), int64(vm.SystemDiskBytes())-512); err != nil {
		t.Fatal(err)
	}
	if err := raw.Truncate(int64(vm.SystemDiskBytes())); err != nil {
		t.Fatal(err)
	}

	pointID := NewID()
	stage, err := repository.Begin(pointID)
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()
	entry, err := stage.WriteChunkedDisk(ctx, vm.ID, vm.SystemDiskBytes(), raw, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := json.Marshal(vm)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := stage.Seal(backup.Manifest{
		Version: backup.ChunkedVersion, ID: pointID, VMID: vm.ID, Definition: metadata,
		CreatedAt: time.Now().UTC(), VirtualBytes: vm.SystemDiskBytes(), Files: []backup.File{entry},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := stage.Publish(); err != nil {
		t.Fatal(err)
	}
	point := backupRestorePoint(t, repository, sealed.Manifest.ID)

	states := t.TempDir()
	if err := unix.Mount("tmpfs", states, "tmpfs", unix.MS_NODEV|unix.MS_NOSUID, "size=64m,mode=0700"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := unix.Unmount(states, 0); err != nil {
			t.Error(err)
		}
	})
	definitions := t.TempDir()
	options := BackupRestoreOptions{VMID: NewID(), ZFSPoolGUID: guid}

	last := make([]byte, backup.DiskChunkBytes)
	if _, err := raw.ReadAt(last, int64(vm.SystemDiskBytes())-int64(len(last))); err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(last))
	chunk := filepath.Join(path, ".chunks-v2", digest[:2], digest)
	hidden := chunk + ".held"
	if err := os.Rename(chunk, hidden); err != nil {
		t.Fatal(err)
	}
	_, failed := restoreLocalVMBackup(ctx, point, options, definitions, states, "")
	if err := os.Rename(hidden, chunk); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(failed, backup.ErrIntegrity) {
		t.Fatalf("restore accepted a missing final chunk: %v", failed)
	}
	if _, err := Load(definitions, options.VMID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed restore published a definition: %v", err)
	}
	datasets, err := exec.CommandContext(ctx, "zfs", "list", "-H", "-o", "name", "-r", pool).Output()
	if err != nil || strings.Contains(string(datasets), options.VMID) {
		t.Fatalf("failed restore retained its unpublished volume: %v: %s", err, datasets)
	}

	restored, err := restoreLocalVMBackup(ctx, point, options, definitions, states, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := discardRestoreVolume(ctx, restored); err != nil {
			t.Error(err)
		}
	})
	if restored.ZFSVolume.PoolGUID != guid || restored.SystemDiskBytes() != vm.SystemDiskBytes() {
		t.Fatalf("incorrect restored storage: %+v", restored)
	}
	device, err := storage.OpenVMVolumeForRead(ctx, restored.ID, restored.ZFSVolume, restored.SystemDiskBytes())
	if err != nil {
		t.Fatal(err)
	}
	defer device.Close()
	compare := exec.CommandContext(ctx, imageTool, "compare", "-f", "raw", "-F", "raw", raw.Name(), importSource)
	compare.ExtraFiles = []*os.File{device}
	if out, err := compare.CombinedOutput(); err != nil {
		t.Fatalf("compare the restored volume: %v: %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(states, "private", "bbhyper-guest-"+restored.ID, backup.DiskName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected local system disk: %v", err)
	}
	again, err := restoreLocalVMBackup(ctx, point, options, definitions, states, "")
	if err != nil || again.ZFSVolume != restored.ZFSVolume {
		t.Fatalf("replayed restore changed the volume: %+v, %v", again.ZFSVolume, err)
	}
	t.Log("BBHYPER_CHUNKED_RESTORE_TO_ZFS_WITH_LIMITED_LOCAL_SPACE_OK")
}
