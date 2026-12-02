package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
	"virtualization-platform/network-engine"
)

const restoreCheckWork = "/var/lib/bbhyper/restore-work"

type RestoreCheckOptions struct {
	Timeout     time.Duration
	Application string
	Arguments   []string
}

func TestLocalBackupRestore(ctx context.Context, repository *backup.Repository, point *backup.Point, options RestoreCheckOptions) (backup.RestoreReport, error) {
	return testLocalBackupRestore(ctx, repository, point, restoreCheckWork, options)
}

func testLocalBackupRestore(ctx context.Context, repository *backup.Repository, point *backup.Point, parent string, options RestoreCheckOptions) (report backup.RestoreReport, err error) {
	if options.Timeout < time.Second || options.Timeout > 30*time.Minute ||
		(options.Application == "" && len(options.Arguments) != 0) || len(options.Arguments) > 64 {
		return report, errors.New("provide a restore timeout between one second and thirty minutes, and arguments only with an application check")
	}

	report = backup.RestoreReport{
		ID: NewID(), TestVMID: NewID(), RecoveryPointID: point.Manifest.ID,
		ManifestSHA256: point.SHA256, StartedAt: time.Now().UTC(),
		BackupCompleted: true, ApplicationHealthStatus: "not-run",
	}
	defer func() {
		report.FinishedAt = time.Now().UTC()
		if err != nil {
			report.Error = err.Error()
		}
		if saveErr := repository.SaveRestoreReport(report); saveErr != nil {
			err = errors.Join(err, fmt.Errorf("save restore check report: %w", saveErr))
		}
	}()

	vm, err := backupRestoreDefinition(point, BackupRestoreOptions{VMID: report.TestVMID, Name: "BBHyper restore check"}, "")
	if err != nil {
		return report, err
	}
	lock, err := lockRestoreCheckDirectory(parent)
	if err != nil {
		return report, err
	}
	defer lock.Close()
	work := filepath.Join(parent, "run-"+report.ID)
	if err := os.Mkdir(work, 0700); err != nil {
		return report, err
	}
	defer func() {
		removeErr := os.RemoveAll(work)
		report.CleanupCompleted = removeErr == nil
		if removeErr != nil {
			err = errors.Join(err, fmt.Errorf("remove restore check workspace: %w", removeErr))
		}
	}()

	if _, err := restoreBackupFiles(ctx, point, vm, work); err != nil {
		return report, err
	}
	report.IntegrityVerified = true
	guest, cancel := context.WithTimeout(ctx, options.Timeout)
	defer cancel()
	err = runRestoredGuestCheck(guest, vm, work, options, &report)
	return report, err
}

func lockRestoreCheckDirectory(path string) (*os.File, error) {
	if err := os.MkdirAll(path, 0700); err != nil {
		return nil, err
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	dir := os.NewFile(uintptr(fd), "restore check workspace root")
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Uid != 0 || stat.Mode&0077 != 0 {
		dir.Close()
		return nil, errors.New("restore check workspace must be private and root-owned")
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		dir.Close()
		return nil, fmt.Errorf("lock restore check workspace: %w", err)
	}
	entries, err := dir.ReadDir(-1)
	if err != nil {
		dir.Close()
		return nil, err
	}
	for _, entry := range entries {
		id, found := strings.CutPrefix(entry.Name(), "run-")
		if !found || !backup.ValidID(id) || !entry.IsDir() {
			continue
		}
		if err := os.RemoveAll(filepath.Join(path, entry.Name())); err != nil {
			dir.Close()
			return nil, err
		}
	}
	return dir, nil
}

func runRestoredGuestCheck(ctx context.Context, vm Definition, work string, options RestoreCheckOptions, report *backup.RestoreReport) error {
	monitor := filepath.Join(work, "qmp.sock")
	agent := filepath.Join(work, "guest-agent.sock")
	args, err := qemuArguments(vm, filepath.Join(work, backup.DiskName), monitor, "", "kvm")
	if err != nil {
		return err
	}
	mac := network.MAC(vm.ID)
	args = append(args,
		"-netdev", "user,id=bbh-test,restrict=on,net=192.0.2.0/24,ipv6=off",
		"-device", "virtio-net-pci,id=bbh-test-nic,netdev=bbh-test,mac="+mac,
		"-device", "virtio-serial-pci,id=bbh-test-serial",
		"-chardev", "socket,id=bbh-test-agent,path="+agent+",server=on,wait=off",
		"-device", "virtserialport,bus=bbh-test-serial.0,chardev=bbh-test-agent,name=org.qemu.guest_agent.0",
		"-sandbox", "on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny",
	)
	command := func(ctx context.Context, executable string, arguments ...string) *exec.Cmd {
		sandbox := []string{
			"--unshare-user", "--disable-userns", "--unshare-pid", "--unshare-net", "--unshare-ipc", "--unshare-uts",
			"--die-with-parent", "--new-session", "--cap-drop", "ALL",
			"--clearenv", "--setenv", "LC_ALL", "C", "--setenv", "PATH", "/usr/bin:/bin",
			"--ro-bind", "/usr", "/usr",
			"--symlink", "usr/bin", "/bin", "--symlink", "usr/lib", "/lib", "--symlink", "usr/lib64", "/lib64",
			"--dev", "/dev", "--dev-bind", "/dev/kvm", "/dev/kvm", "--proc", "/proc", "--tmpfs", "/tmp",
			"--bind", work, work, "--chdir", work, "--remount-ro", "/", "--", executable,
		}
		cmd := exec.CommandContext(ctx, diskConverter, append(sandbox, arguments...)...)
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		return cmd
	}
	start := func(ctx context.Context) error { return command(ctx, QEMU, args...).Run() }
	guest, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	var result error
	go func() {
		if vm.GuestFirmware.TPM2 {
			result = runWithGuestTPMCommand(guest, work, work, start, command)
		} else {
			result = start(guest)
		}
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for the restored guest agent: %w", ctx.Err())
		case <-done:
			if result != nil {
				return fmt.Errorf("the test VM stopped before boot verification: %w", result)
			}
			return errors.New("the test VM stopped before boot verification")
		case <-ticker.C:
		}

		attempt, stop := context.WithTimeout(ctx, 3*time.Second)
		err := withRestoreGuestAgent(attempt, agent, func(client *restoreGuestAgent) error {
			return client.call("guest-ping", nil, nil)
		})
		stop()
		if err == nil {
			break
		}
	}
	report.GuestAgentVerified = true
	state, err := State(ctx, monitor)
	if err != nil || !state.Running {
		return errors.New("the test VM stopped before boot verification")
	}
	report.BootVerified = true
	report.RestoreTested = true
	if options.Application == "" {
		return nil
	}
	report.ApplicationHealthStatus = "failed"
	if err := withRestoreGuestAgent(ctx, agent, func(client *restoreGuestAgent) error {
		return verifyRestoreApplication(ctx, client, options.Application, options.Arguments)
	}); err != nil {
		return err
	}
	if state, err := State(ctx, monitor); err != nil || !state.Running {
		return errors.New("the test VM stopped during the application check")
	}
	report.ApplicationHealthStatus = "passed"
	return nil
}
