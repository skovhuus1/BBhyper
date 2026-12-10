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
	withoutNIC  bool
	runtimePath string
	exercise    *restoredExerciseNetwork
}

func TestLocalBackupRestore(ctx context.Context, repository *backup.Repository, point *backup.Point, options RestoreCheckOptions) (backup.RestoreReport, error) {
	return testLocalBackupRestore(ctx, repository, point, restoreCheckWork, options)
}

func testLocalBackupRestore(ctx context.Context, repository *backup.Repository, point *backup.Point, parent string, options RestoreCheckOptions) (backup.RestoreReport, error) {
	if options.Timeout < time.Second || options.Timeout > 30*time.Minute ||
		(options.Application == "" && len(options.Arguments) != 0) || len(options.Arguments) > 64 {
		return backup.RestoreReport{}, errors.New("provide a restore timeout between one second and thirty minutes, and arguments only with an application check")
	}

	report, err := executeLocalRestoreCheck(ctx, point, parent, NewID(), options)
	if saveErr := repository.SaveRestoreReport(report); saveErr != nil {
		err = errors.Join(err, fmt.Errorf("save restore check report: %w", saveErr))
	}
	return report, err
}

func executeLocalRestoreCheck(ctx context.Context, point *backup.Point, parent, id string, options RestoreCheckOptions) (report backup.RestoreReport, err error) {
	report = backup.RestoreReport{
		ID: id, TestVMID: NewID(), RecoveryPointID: point.Manifest.ID,
		ManifestSHA256: point.SHA256, StartedAt: time.Now().UTC(),
		BackupCompleted: true, ApplicationHealthStatus: "not-run",
	}
	defer func() {
		report.FinishedAt = time.Now().UTC()
		if err != nil {
			report.Error = err.Error()
			if report.ErrorCode == "" {
				report.ErrorCode = restoreCheckFailure(err, report.ApplicationHealthStatus)
			}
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
	runtime := work
	if options.runtimePath != "" {
		runtime = options.runtimePath
	}
	defer func() {
		removeErr := os.RemoveAll(work)
		report.CleanupCompleted = removeErr == nil
		if removeErr != nil {
			report.ErrorCode = "backup_check_cleanup_failed"
			err = errors.Join(err, fmt.Errorf("remove restore check workspace: %w", removeErr))
		}
	}()
	if _, err := restoreBackupFiles(ctx, point, vm, work, true, nil); err != nil {
		return report, err
	}
	report.IntegrityVerified = true
	guest, cancel := context.WithTimeout(ctx, options.Timeout)
	defer cancel()
	err = runRestoredGuestCheck(guest, vm, work, runtime, options, &report)
	return report, err
}

func restoreCheckFailure(err error, applicationStatus string) string {
	switch {
	case applicationStatus == "failed":
		return "backup_check_application_failed"
	case errors.Is(err, context.DeadlineExceeded):
		return "backup_check_timeout"
	case errors.Is(err, backup.ErrIntegrity):
		return "backup_catalog_integrity"
	case errors.Is(err, backup.ErrSFTPHostKey):
		return "backup_sftp_host_key"
	case errors.Is(err, backup.ErrManagedRepository), errors.Is(err, backup.ErrSFTPRepository), errors.Is(err, backup.ErrBackupMount), errors.Is(err, backup.ErrS3Repository):
		return "backup_repository_unavailable"
	case errors.Is(err, ErrImportUnavailable):
		return "vm_firmware_unavailable"
	case errors.Is(err, os.ErrNotExist):
		return "backup_catalog_missing"
	case errors.Is(err, ErrDiskCapacity), errors.Is(err, unix.ENOSPC), errors.Is(err, unix.EDQUOT):
		return "vm_disk_capacity"
	default:
		return "backup_check_failed"
	}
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

func runRestoredGuestCheck(ctx context.Context, vm Definition, work, runtime string, options RestoreCheckOptions, report *backup.RestoreReport) error {
	guest, err := launchRestoredTestGuest(ctx, vm, work, runtime, options)
	if err != nil {
		return err
	}
	defer guest.stop()
	return guest.check(ctx, options, report, nil)
}

type restoredTestGuest struct {
	monitor string
	cancel  context.CancelFunc
	done    chan struct{}
	err     error // read only after done is closed
}

func (guest *restoredTestGuest) stop() {
	guest.cancel()
	<-guest.done
}

func (guest *restoredTestGuest) running(ctx context.Context) bool {
	state, err := State(ctx, guest.monitor)
	return err == nil && state.Running
}

func launchRestoredTestGuest(ctx context.Context, vm Definition, work, runtime string, options RestoreCheckOptions) (*restoredTestGuest, error) {
	if err := vm.checkNestedVirtualization(); err != nil {
		return nil, err
	}
	monitor := filepath.Join(runtime, "qmp.sock")
	vm.GuestAgentEnabled = true
	if options.withoutNIC || options.exercise != nil {
		vm.NetworkVLAN = 0
		vm.SetAdditionalNetworkAdapters("")
	}
	args, err := qemuArguments(vm, filepath.Join(work, backup.DiskName), monitor, "", "kvm")
	if err != nil {
		return nil, err
	}
	if vm.DataDiskController {
		args = addQEMUDataDiskController(args)
	}
	// The disposable work directory is the only persistent mount in the
	// restore sandbox. QEMU opens the restored copies from that directory.
	for _, disk := range vm.DataDisks {
		if disk == (VMDataDisk{}) {
			continue
		}
		args, err = appendQEMUDataDiskPath(args, disk, filepath.Join(work, disk.fileName()))
		if err != nil {
			return nil, err
		}
	}
	if options.exercise != nil {
		socket := strings.ReplaceAll(filepath.Join(options.exercise.directory, exerciseSocketName), ",", ",,")
		args = append(args, "-netdev", "stream,id=bbh-test,server=off,addr.type=unix,addr.path="+socket,
			"-device", string(vm.NICModel.Effective())+",id=bbh-test-nic,netdev=bbh-test,mac="+options.exercise.mac)
	} else if !options.withoutNIC {
		args = append(args, "-netdev", "user,id=bbh-test,restrict=on,net=192.0.2.0/24,ipv6=off",
			"-device", "virtio-net-pci,id=bbh-test-nic,netdev=bbh-test,mac="+network.MAC(vm.ID))
	}
	args = append(args, "-sandbox", "on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny")
	command := func(ctx context.Context, executable string, arguments ...string) *exec.Cmd {
		sandbox := []string{
			"--unshare-user", "--disable-userns", "--unshare-pid", "--unshare-net", "--unshare-ipc", "--unshare-uts",
			"--die-with-parent", "--new-session", "--cap-drop", "ALL",
			"--clearenv", "--setenv", "LC_ALL", "C", "--setenv", "PATH", "/usr/bin:/bin",
			"--ro-bind", "/usr", "/usr",
			"--symlink", "usr/bin", "/bin", "--symlink", "usr/lib", "/lib", "--symlink", "usr/lib64", "/lib64",
			"--dev", "/dev", "--dev-bind", "/dev/kvm", "/dev/kvm", "--proc", "/proc", "--tmpfs", "/tmp",
			"--bind", work, work,
		}
		if runtime != work {
			sandbox = append(sandbox, "--bind", runtime, runtime)
		}
		if options.exercise != nil {
			// Bind only this segment's socket directory, never a sibling
			// guest's guest-agent or QMP runtime directory.
			directory := options.exercise.directory
			sandbox = append(sandbox, "--ro-bind", directory, directory)
		}
		sandbox = append(sandbox, "--chdir", work, "--remount-ro", "/", "--", executable)
		cmd := exec.CommandContext(ctx, diskConverter, append(sandbox, arguments...)...)
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		return cmd
	}
	start := func(ctx context.Context) error { return command(ctx, QEMU, args...).Run() }
	lifetime, cancel := context.WithCancel(ctx)
	guest := &restoredTestGuest{monitor: monitor, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(guest.done)
		if vm.GuestFirmware.TPM2 {
			guest.err = runWithGuestTPMCommand(lifetime, work, runtime, start, command)
		} else {
			guest.err = start(lifetime)
		}
	}()
	return guest, nil
}

func (guest *restoredTestGuest) check(ctx context.Context, options RestoreCheckOptions, report *backup.RestoreReport, addressVerified *bool) error {
	socket := guestAgentSocket(guest.monitor)
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for the restored guest agent: %w", ctx.Err())
		case <-guest.done:
			if guest.err != nil {
				return fmt.Errorf("the test VM stopped before boot verification: %w", guest.err)
			}
			return errors.New("the test VM stopped before boot verification")
		case <-ticker.C:
		}

		attempt, stop := context.WithTimeout(ctx, 3*time.Second)
		err := withGuestAgent(attempt, socket, func(client *guestAgent) error {
			return client.call("guest-ping", nil, nil)
		})
		stop()
		if err == nil {
			break
		}
	}
	report.GuestAgentVerified = true
	if !guest.running(ctx) {
		return errors.New("the test VM stopped before boot verification")
	}
	report.BootVerified = true
	report.RestoreTested = true
	if options.exercise != nil {
		if err := options.exercise.waitForAddress(ctx, socket); err != nil {
			report.ErrorCode = "vm_exercise_network_address"
			return err
		}
		if addressVerified != nil {
			*addressVerified = true
		}
	}
	if options.Application != "" {
		report.ApplicationHealthStatus = "failed"
		if err := withGuestAgent(ctx, socket, func(client *guestAgent) error {
			return verifyRestoreApplication(ctx, client, options.Application, options.Arguments)
		}); err != nil {
			return err
		}
		if !guest.running(ctx) {
			return errors.New("the test VM stopped during the application check")
		}
		report.ApplicationHealthStatus = "passed"
	}
	if options.withoutNIC || options.exercise != nil {
		report.ReadyAt = time.Now().UTC()
	}
	return nil
}
