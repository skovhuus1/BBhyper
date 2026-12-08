package compute

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"virtualization-platform/backup-engine"
)

func TestNativeManagedBackupMountLifecycle(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_MANAGED_BACKUP_MOUNT") != "1" || os.Geteuid() != 0 {
		t.Skip("requires a disposable BBHyper host with systemd, FUSE and guestmount")
	}
	ctx := t.Context()
	work := t.TempDir()
	tree := filepath.Join(work, "files")
	if err := os.Mkdir(tree, 0700); err != nil {
		t.Fatal(err)
	}
	want := []byte{0, 'B', 'B', 'H', 255}
	if err := os.WriteFile(filepath.Join(tree, "proof.bin"), want, 0600); err != nil {
		t.Fatal(err)
	}
	raw := filepath.Join(work, "source.raw")
	if err := os.WriteFile(raw, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(raw, 48<<20); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.CommandContext(ctx, "/usr/sbin/mkfs.ext4", "-F", "-q", "-d", tree, raw).CombinedOutput(); err != nil {
		t.Fatalf("format source disk: %v: %s", err, output)
	}
	point := recoveryTestPoint(t, work, raw)
	repository := backup.ManagedRepository{ID: NewID(), Name: "Mount lifecycle fixture", Path: filepath.Join(work, "repository")}
	if err := backup.RegisterManagedRepository(repository); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(filepath.Join(backup.ManagedRepositoriesDir, repository.ID+".json"))
	id := NewID()
	unit := backupMountUnitPrefix + id + ".service"
	t.Cleanup(func() {
		_ = exec.Command("/usr/bin/systemctl", "stop", unit).Run()
		_ = exec.Command("/usr/bin/systemctl", "reset-failed", unit).Run()
	})
	input := BackupMountSelection{Source: backup.VerificationRequest{RepositoryID: repository.ID,
		PointID: point.Manifest.ID, ManifestSHA256: point.SHA256}, Device: "/dev/sda"}
	start := BackupMountOperation{ID: id, Action: "start", Selection: &input}
	status := BackupMountOperation{ID: id, Action: "status"}
	stop := BackupMountOperation{ID: id, Action: "stop"}
	get := func(operation BackupMountOperation, lifetime time.Duration) BackupMountStatus {
		t.Helper()
		result, err := applyBackupMountOperation(ctx, operation, backupMountProgram, lifetime)
		if err != nil || !result.Valid(id) {
			t.Fatalf("backup mount operation %s: %+v, %v", operation.Action, result, err)
		}
		return result
	}
	wait := func(target string) BackupMountStatus {
		t.Helper()
		deadline := time.Now().Add(150 * time.Second)
		var latest BackupMountStatus
		for time.Now().Before(deadline) {
			latest = get(status, backupMountLifetime)
			if latest.State == target {
				return latest
			}
			if latest.State == "failed" {
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
		log, _ := exec.Command("/usr/bin/journalctl", "--no-pager", "-n", "25", "-u", unit).CombinedOutput()
		t.Fatalf("expected mount state %s, got %+v: %s", target, latest, log)
		return latest
	}
	if result := get(status, backupMountLifetime); result.State != "idle" {
		t.Fatalf("new mount ID reported an existing session: %+v", result)
	}
	get(start, backupMountLifetime)
	mounted := wait("mounted")
	if replay := get(start, backupMountLifetime); replay != mounted {
		t.Fatalf("start retry changed the active mount: %+v", replay)
	}
	changed := input
	changed.Device = "/dev/sda1"
	if _, err := ApplyBackupMountOperation(ctx, BackupMountOperation{ID: id, Action: "start", Selection: &changed}); !errors.Is(err, ErrBackupJobConflict) {
		t.Fatalf("a different request changed the active mount: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(mounted.Mountpoint, "proof.bin")); err != nil || !bytes.Equal(data, want) {
		t.Fatalf("host could not read the systemd worker's mount: %x, %v", data, err)
	}
	get(stop, backupMountLifetime)
	wait("idle")
	if _, err := os.Stat(backupMountWork(id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stop left the private mount directory: %v", err)
	}

	wrong := input
	wrong.Source.ManifestSHA256 = strings.Repeat("0", 64)
	get(BackupMountOperation{ID: id, Action: "start", Selection: &wrong}, backupMountLifetime)
	if failed := wait("failed"); failed.ErrorCode != "backup_catalog_integrity" {
		t.Fatalf("wrong digest returned the wrong failure: %+v", failed)
	}
	get(start, 3*time.Second)
	wait("mounted")
	wait("expired")
	if _, err := os.Stat(backupMountWork(id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expiry left the private mount directory: %v", err)
	}
	if err := point.Verify(ctx); err != nil {
		t.Fatal(err)
	}
	t.Log("BBHYPER_MANAGED_BACKUP_MOUNT_REPLAY_STOP_AND_EXPIRY_OK")
}
