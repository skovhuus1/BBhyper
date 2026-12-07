package compute

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestNativeRecoverPreservedQCOW2Files(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_BACKUP_FILES") != "1" || os.Geteuid() != 0 {
		t.Skip("requires a disposable Debian host with guestfish and Bubblewrap")
	}
	ctx := t.Context()
	work, definitions, state, runtime := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	source := RecoveryDiskAnalysisRequest{VMID: NewID()}
	diskDir := filepath.Join(state, recoveryStateDirectoryPrefix+source.VMID)
	tree := filepath.Join(work, "tree")
	for _, directory := range []string{diskDir, tree} {
		if err := os.Mkdir(directory, 0700); err != nil {
			t.Fatal(err)
		}
	}
	content := []byte{0, 0xff, 'B', 'B', 'H', '\n'}
	if err := os.WriteFile(filepath.Join(tree, "bevis æ.bin"), content, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("bevis æ.bin", filepath.Join(tree, "link")); err != nil {
		t.Fatal(err)
	}
	raw := filepath.Join(work, "fixture.raw")
	if err := os.WriteFile(raw, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(raw, 48<<20); err != nil {
		t.Fatal(err)
	}
	run := func(program string, args ...string) {
		t.Helper()
		if output, err := exec.CommandContext(ctx, program, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v: %s", program, args, err, output)
		}
	}
	run("/usr/sbin/mkfs.ext4", "-F", "-q", "-d", tree, raw)
	disk := filepath.Join(diskDir, "disk.qcow2")
	run(imageTool, "convert", "-f", "raw", "-O", "qcow2", raw, disk)
	if err := os.Chmod(disk, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(disk, 65534, 65534); err != nil {
		t.Fatal(err)
	}
	source.Revision = recoveryTestRevision(t, disk)
	before, err := os.ReadFile(disk)
	if err != nil {
		t.Fatal(err)
	}
	read := recoveryDiskGuestReader(ctx, source, definitions, state, runtime)
	filesystems, err := read.filesystems()
	if err != nil || len(filesystems) != 1 || filesystems[0].Type != "ext4" {
		t.Fatalf("read preserved filesystems: %+v, %v", filesystems, err)
	}
	device := filesystems[0].Device
	entries, err := read.directory(device, "/")
	if err != nil || !slices.Contains(entries, BackupDirectoryEntry{Name: "bevis æ.bin"}) {
		t.Fatalf("read preserved directory: %+v, %v", entries, err)
	}
	target := filepath.Join(work, "restored.bin")
	result, err := read.recoverFile(ctx, device, "/bevis æ.bin", target)
	if err != nil || result.Bytes != int64(len(content)) || result.SHA256 != fmt.Sprintf("%x", sha256.Sum256(content)) {
		t.Fatalf("recover preserved file: %+v, %v", result, err)
	}
	restored, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(restored, content) {
		t.Fatalf("recovered file on disk: %x, %v", restored, err)
	}
	if _, err := read.recoverFile(ctx, device, "/bevis æ.bin", target); !errors.Is(err, os.ErrExist) {
		t.Fatalf("occupied destination accepted: %v", err)
	}
	rejected := filepath.Join(work, "rejected.bin")
	if _, err := read.recoverFile(ctx, device, "/link", rejected); err == nil {
		t.Fatal("symbolic guest link accepted")
	}
	if _, err := os.Stat(rejected); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected file was published: %v", err)
	}
	stale := source
	stale.Revision = fmt.Sprintf("%064x", 1)
	if _, err := recoveryDiskGuestReader(ctx, stale, definitions, state, runtime).filesystems(); !errors.Is(err, ErrImportChanged) {
		t.Fatalf("stale revision accepted: %v", err)
	}
	after, err := os.ReadFile(disk)
	if err != nil || !bytes.Equal(before, after) || source.Revision != recoveryTestRevision(t, disk) {
		t.Fatalf("file recovery changed the source: %v", err)
	}
	changedDuringRead := guestRecoveryReader(func(operations []string, consume func(io.Reader) error) error {
		return read(operations, func(stream io.Reader) error {
			if err := consume(stream); err != nil {
				return err
			}
			changed := time.Unix(1, 0)
			return os.Chtimes(disk, changed, changed)
		})
	})
	if _, err := changedDuringRead.recoverFile(ctx, device, "/bevis æ.bin", rejected); !errors.Is(err, ErrImportChanged) {
		t.Fatalf("disk revision changed during extraction: %v", err)
	}
	if _, err := os.Stat(rejected); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a file from the changed disk was published: %v", err)
	}
	t.Log("BBHYPER_PRESERVED_QCOW2_FILE_RECOVERY_OK")
}
