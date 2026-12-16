package compute

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
)

func checkNativeBackupMount(t *testing.T, compute, repo string, point *backup.Point, diskID, device, file string, want []byte, link string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	args := []string{"backup", "mount-read-only", "--repository", repo, "--id", point.Manifest.ID, "--device", device}
	if diskID != "" {
		args = append(args, "--disk-id", diskID)
	}
	rejected, err := exec.CommandContext(ctx, compute, slices.Concat(args, []string{"--expect-manifest", strings.Repeat("0", 64)})...).CombinedOutput()
	if err == nil || !bytes.Contains(rejected, []byte("expected recovery point digest does not match")) {
		t.Fatalf("mount accepted a different manifest: %v: %s", err, rejected)
	}
	cmd := exec.CommandContext(ctx, compute, append(args, "--expect-manifest", point.SHA256)...)
	var diagnostics bytes.Buffer
	cmd.Stderr = &diagnostics
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var receipt struct {
		RecoveryPointID string `json:"recoveryPointId"`
		ManifestSHA256  string `json:"manifestSha256"`
		DiskID          string `json:"diskId"`
		Mountpoint      string `json:"mountpoint"`
	}
	readErr := json.NewDecoder(stdout).Decode(&receipt)
	defer func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		if err := cmd.Wait(); err != nil {
			t.Errorf("release backup mount: %v: %s", err, &diagnostics)
		}
		if receipt.Mountpoint != "" {
			if _, err := os.Lstat(filepath.Dir(receipt.Mountpoint)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("released mount left its private directory: %v", err)
			}
		}
		if err := point.Verify(t.Context()); err != nil {
			t.Errorf("verified backup changed after mounting: %v", err)
		}
	}()
	if readErr != nil || receipt.RecoveryPointID != point.Manifest.ID || receipt.ManifestSHA256 != point.SHA256 ||
		receipt.DiskID != diskID || !strings.HasPrefix(receipt.Mountpoint, "/run/bbhyper-backup-mount-") {
		t.Fatalf("unexpected mount receipt %v: %+v", readErr, receipt)
	}
	var filesystem unix.Statfs_t
	if err := unix.Statfs(receipt.Mountpoint, &filesystem); err != nil || filesystem.Type != unix.FUSE_SUPER_MAGIC {
		t.Fatalf("expected a host FUSE mount: %+v, %v", filesystem, err)
	}
	const restriction = unix.ST_RDONLY | unix.ST_NODEV | unix.ST_NOSUID | unix.ST_NOEXEC
	if filesystem.Flags&restriction != restriction {
		t.Fatalf("unexpected mount flags: %#x", filesystem.Flags)
	}
	if data, err := os.ReadFile(filepath.Join(receipt.Mountpoint, file)); err != nil || !bytes.Equal(data, want) {
		t.Fatalf("mounted file differs: %x, %v", data, err)
	}
	if err := os.WriteFile(filepath.Join(receipt.Mountpoint, "host-write"), want, 0600); !errors.Is(err, syscall.EROFS) {
		t.Fatalf("mount did not refuse a guest write: %v", err)
	}
	if fileHandle, err := os.OpenFile(filepath.Join(receipt.Mountpoint, file), os.O_WRONLY, 0); err == nil {
		fileHandle.Close()
		t.Fatal("existing mounted file could be opened for writing")
	} else if !errors.Is(err, syscall.EROFS) {
		t.Fatalf("unexpected write error: %v", err)
	}
	t.Log("verified live mount read, existing file protection and create denial")
	if link != "" {
		if _, err := os.ReadFile(filepath.Join(receipt.Mountpoint, link)); !errors.Is(err, syscall.ELOOP) {
			t.Fatalf("mount allowed symlink traversal: %v", err)
		}
	}
}
