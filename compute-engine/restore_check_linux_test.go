package compute

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"virtualization-platform/backup-engine"
	"virtualization-platform/network-engine"
)

func TestNativeRestoreHealthCheck(t *testing.T) {
	guest := os.Getenv("BBHYPER_TEST_RESTORE_GUEST")
	if guest == "" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable KVM system with the restore check guest disk")
	}
	work := t.TempDir()
	point := recoveryTestPointWithDefinition(t, work, guest, func(vm *Definition) { vm.GuestAgentEnabled = true })
	repository, err := backup.OpenRepository(filepath.Join(work, "repository"))
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	workspace, err := os.MkdirTemp("/tmp", "bbh-check-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(workspace) })
	stale := filepath.Join(workspace, "run-"+NewID())
	if err := os.Mkdir(stale, 0700); err != nil {
		t.Fatal(err)
	}

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			_ = connection.SetDeadline(time.Now().Add(2 * time.Second))
			_, _ = connection.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nOK"))
			_ = connection.Close()
		}
	}()

	ctx := t.Context()
	pass, err := testLocalBackupRestore(ctx, repository, point, workspace, RestoreCheckOptions{
		Timeout: time.Minute, Application: "/bin/check-app", Arguments: []string{port, network.MAC(point.Manifest.VMID)},
	})
	if err != nil || !pass.BackupCompleted || !pass.IntegrityVerified || !pass.BootVerified ||
		!pass.GuestAgentVerified || !pass.RestoreTested || pass.ApplicationHealthStatus != "passed" ||
		!pass.CleanupCompleted || pass.TestVMID == point.Manifest.VMID {
		t.Fatalf("boot, isolated network and application check: %+v, %v", pass, err)
	}
	fail, err := testLocalBackupRestore(ctx, repository, point, workspace, RestoreCheckOptions{
		Timeout: time.Minute, Application: "/bin/check-app", Arguments: []string{"fail"},
	})
	if err == nil || !strings.Contains(err.Error(), "exited with status 7") ||
		!fail.IntegrityVerified || !fail.RestoreTested || fail.ApplicationHealthStatus != "failed" || !fail.CleanupCompleted {
		t.Fatalf("restore and application outcomes should be independent: %+v, %v", fail, err)
	}
	if err := point.Verify(ctx); err != nil {
		t.Fatalf("the restore check changed the backup: %v", err)
	}

	file, err := os.OpenFile(filepath.Join(work, "repository", point.Manifest.ID, backup.DiskName), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.WriteAt([]byte{0}, 0)
	file.Close()
	if err != nil {
		t.Fatal(err)
	}
	corrupt, err := testLocalBackupRestore(ctx, repository, point, workspace, RestoreCheckOptions{Timeout: time.Minute})
	if !errors.Is(err, backup.ErrIntegrity) || corrupt.IntegrityVerified || corrupt.RestoreTested ||
		corrupt.ApplicationHealthStatus != "not-run" || !corrupt.CleanupCompleted {
		t.Fatalf("corrupted recovery point was marked healthy: %+v, %v", corrupt, err)
	}
	if files, err := os.ReadDir(workspace); err != nil || len(files) != 0 {
		t.Fatalf("restore check left temporary VM files: %v, %v", files, err)
	}
	reports, err := repository.RestoreReports(point)
	if err != nil || len(reports) != 3 || reports[0].ID != corrupt.ID || reports[1].ID != fail.ID || reports[2].ID != pass.ID {
		t.Fatalf("persisted restore reports: %+v, %v", reports, err)
	}
	if compute := os.Getenv("BBHYPER_TEST_BACKUP_COMPUTE"); compute != "" {
		command := exec.CommandContext(ctx, compute, "backup", "test-results", "--repository", filepath.Join(work, "repository"),
			"--id", point.Manifest.ID, "--expect-manifest", point.SHA256)
		data, err := command.CombinedOutput()
		var listed []backup.RestoreReport
		if err != nil || json.Unmarshal(data, &listed) != nil || len(listed) != len(reports) || listed[2].ID != pass.ID {
			t.Fatalf("list restore reports with the CLI: %v: %s", err, data)
		}
	}

	empty := t.TempDir()
	raw := filepath.Join(empty, "empty.raw")
	if err := os.WriteFile(raw, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(raw, 12<<20); err != nil {
		t.Fatal(err)
	}
	unbootable := recoveryTestPoint(t, empty, raw)
	other, err := backup.OpenRepository(filepath.Join(empty, "repository"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	checked, err := testLocalBackupRestore(ctx, other, unbootable, workspace, RestoreCheckOptions{Timeout: 3 * time.Second})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unbootable recovery point did not hit the guest-agent timeout: %+v, %v", checked, err)
	}
	if !checked.IntegrityVerified || checked.BootVerified || checked.GuestAgentVerified || checked.RestoreTested || !checked.CleanupCompleted {
		t.Fatalf("integrity alone was reported as a successful restore: %+v", checked)
	}
}
