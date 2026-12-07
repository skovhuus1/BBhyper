package update

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"syscall"
	"time"

	"virtualization-platform/backup-engine"
	"virtualization-platform/host-os"
)

const bootRebootGuard = hostos.RebootReservation
const bootRebootUnitPrefix = "bbh-update-reboot-"

const vmImportUnit = "bbhyper-vm-import@"
const vmExportUnit = "bbhyper-vm-export@"
const guestFilesystemUnit = "bbhyper-guest-filesystem@"
const snapshotRestoreUnit = "bbhyper-snapshot-restore@"
const backupVerifyUnit = "bbhyper-backup-verify@"
const backupOffsiteVerifyUnit = "bbhyper-backup-verify-offsite@"
const backupRetentionUnit = "bbhyper-backup-retention@"
const backupCreateUnit = "bbhyper-backup-create@"
const backupRestoreUnit = "bbhyper-backup-restore@"
const backupCheckUnit = "bbhyper-backup-check@"
const backupCheckFetchUnit = "bbhyper-backup-check-fetch@"
const backupRemoteCheckUnit = "bbhyper-backup-check-remote@"
const backupCopyUnit = "bbhyper-backup-copy@"
const backupRemoteCopyUnit = "bbhyper-backup-copy-remote@"

var bootGuestUnits = []string{"bbhyper-vm@", "bbhyper-container@", "bbhyper-container-job@", vmImportUnit, vmExportUnit, guestFilesystemUnit, snapshotRestoreUnit, backupVerifyUnit, backupOffsiteVerifyUnit, backupRetentionUnit, backupCreateUnit, backupRestoreUnit, backupCheckUnit, backupCheckFetchUnit, backupRemoteCheckUnit, backupCopyUnit, backupRemoteCopyUnit}

// BootNodeRebootSupported is advertised only when the installed guest service
// templates can prevent new workloads from starting during an update reboot.
func BootNodeRebootSupported() bool {
	system, err := os.OpenRoot("/")
	if err != nil {
		return false
	}
	defer system.Close()
	return checkBootGuestGuards(system) == nil
}

func checkBootGuestGuards(system *os.Root) error {
	for _, kind := range bootGuestUnits {
		unit := "etc/systemd/system/" + kind + ".service"
		if err := validateNodeParent(system, unit, false, false); err != nil {
			return err
		}
		info, err := system.Lstat(unit)
		if (kind == vmImportUnit || kind == vmExportUnit || kind == guestFilesystemUnit || kind == snapshotRestoreUnit || kind == backupVerifyUnit || kind == backupOffsiteVerifyUnit || kind == backupRetentionUnit || kind == backupCreateUnit || kind == backupRestoreUnit || kind == backupCheckUnit || kind == backupCheckFetchUnit || kind == backupRemoteCheckUnit || kind == backupCopyUnit || kind == backupRemoteCopyUnit) && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		uid, _ := nodeOwner(info)
		data, err := readMetadata(system, unit, 32<<10)
		if err != nil || uid != 0 || info.Mode().Perm()&0022 != 0 ||
			!strings.Contains("\n"+string(data), "\nAssertPathExists=!/"+bootRebootGuard+"\n") {
			return errors.New("the installed guest services cannot guard an update reboot")
		}
	}
	return nil
}

func queueBootUpdateReboot(ctx context.Context, system *os.Root, prior BootNodeUpdate, operation string) (BootNodeUpdate, error) {
	if err := requireOwnedBootReservation(system, prior.ScheduledBoot); err != nil {
		return BootNodeUpdate{}, err
	}
	unit := bootRebootUnitPrefix + operation
	if prior.State == "rebooting" && rebootUnitActive(ctx, unit) {
		return prior, nil
	}
	if err := checkBootGuestGuards(system); err != nil {
		return BootNodeUpdate{}, err
	}
	// Load the protected templates before creating the transient timer. A reload
	// and the timer's first activation must not compete for the same unit files.
	reload, cancelReload := context.WithTimeout(ctx, 45*time.Second)
	err := exec.CommandContext(reload, "/usr/bin/systemctl", "daemon-reload").Run()
	reloadErr := reload.Err()
	cancelReload()
	if err != nil {
		return BootNodeUpdate{}, errors.Join(errors.New("could not load the guest startup guards"), err, reloadErr)
	}
	// Start the timer before creating the guard. If this process is killed before
	// the approval is saved, the timer can release its guard without rebooting.
	arm, cancelArm := context.WithTimeout(ctx, 20*time.Second)
	err = exec.CommandContext(arm, "/usr/bin/systemd-run", "--quiet", "--collect", "--unit="+unit,
		"--on-active=8s", "--timer-property=AccuracySec=1s", "/usr/lib/bbhyper/bbhyper-release", "run-boot-reboot", "--operation", operation).Run()
	armErr := arm.Err()
	cancelArm()
	if err != nil && !rebootUnitActive(context.WithoutCancel(ctx), unit) {
		return BootNodeUpdate{}, errors.Join(err, armErr)
	}
	handoff := false
	defer func() {
		if !handoff {
			_ = releaseGuestStarts(system, operation)
			cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer stop()
			_ = exec.CommandContext(cleanup, "/usr/bin/systemctl", "--no-block", "stop", unit+".timer").Run()
		}
	}()
	if err := lockGuestStarts(system, operation); err != nil {
		return BootNodeUpdate{}, err
	}
	check, cancelCheck := context.WithTimeout(ctx, 30*time.Second)
	defer cancelCheck()
	if err := checkRebootWorkloads(check); err != nil {
		return BootNodeUpdate{}, errors.Join(err, check.Err())
	}
	request := prior
	request.State, request.OperationID, request.Error = "rebooting", operation, ""
	if err := saveBootUpdate(system, request); err != nil {
		return BootNodeUpdate{}, err
	}
	handoff = true
	return request, nil
}

// RunApprovedBootNodeReboot is invoked by the timer on the authorizing boot.
func RunApprovedBootNodeReboot(ctx context.Context, operation string) error {
	if !validBootID(operation) {
		return ErrBootUpdateChanged
	}
	groups, err := os.ReadFile("/proc/self/cgroup")
	if err != nil || !strings.Contains("\n"+string(groups), "\n0::/system.slice/"+bootRebootUnitPrefix+operation+".service\n") {
		return errors.New("the reboot must run in the update reboot service")
	}
	lockWait, stop := context.WithTimeout(ctx, 40*time.Second)
	defer stop()
	system, unlock, err := waitBootUpdateRoot(lockWait)
	if err != nil {
		return err
	}
	defer unlock()
	request, err := readBootUpdate(system)
	if err != nil {
		return err
	}
	if request == nil || request.State != "rebooting" || request.OperationID != operation {
		return errors.Join(ErrBootUpdateChanged, releaseGuestStarts(system, operation))
	}
	if err := requireOwnedBootReservation(system, request.ScheduledBoot); err != nil {
		return errors.Join(err, markRebootFailed(system, *request, err.Error()))
	}
	guard, err := readMetadata(system, bootRebootGuard, 65)
	if err != nil || string(guard) != operation+"\n" {
		const reason = "the guest startup guard is missing or changed"
		return errors.Join(errors.New(reason), markRebootFailed(system, *request, reason))
	}
	check, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := checkSealedGuestWorkloads(check, system); err != nil {
		return errors.Join(err, markRebootFailed(system, *request, err.Error()))
	}
	if err := recordGuestRestart(system, request.OperationID, request.ScheduledBoot, guestRestartUpdate); err != nil {
		return errors.Join(err, markRebootFailed(system, *request, err.Error()))
	}
	if err := protectGuestRestart(ctx, system, request.OperationID); err != nil {
		return errors.Join(err, markRebootFailed(system, *request, "quorum did not confirm the planned host restart"))
	}
	if err := requestSystemReboot(check); err != nil {
		return errors.Join(err, markRebootFailed(system, *request, "systemd did not accept the requested host restart"))
	}
	return nil
}

func requestSystemReboot(ctx context.Context) error {
	if err := exec.CommandContext(ctx, "/usr/bin/systemctl", "--no-block", "--check-inhibitors=yes", "reboot").Run(); err != nil {
		// PID 1 can stop this service as it accepts the shutdown transaction.
		// When the request is still observable in the job queue, keep the guard.
		reconcile, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		output, probeErr := exec.CommandContext(reconcile, "/usr/bin/systemctl", "--no-legend", "--no-pager", "list-jobs", "reboot.target").Output()
		if probeErr == nil && len(strings.TrimSpace(string(output))) != 0 {
			return nil
		}
		return err
	}
	return nil
}

func requireOwnedBootReservation(system *os.Root, scheduledBoot string) error {
	boot, err := currentBootID()
	if err != nil {
		return err
	}
	owned, _, err := bootUpdateTrigger(system)
	if err != nil {
		return err
	}
	if !owned || boot != scheduledBoot {
		return ErrBootUpdateChanged
	}
	return rejectOtherUpdateTrigger(system)
}

func rebootUnitActive(ctx context.Context, unit string) bool {
	check, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return exec.CommandContext(check, "/usr/bin/systemctl", "is-active", "--quiet", unit+".timer", unit+".service").Run() == nil
}

func waitBootUpdateRoot(ctx context.Context) (*os.Root, func(), error) {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		system, unlock, err := lockBootUpdateRoot()
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return system, unlock, err
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-tick.C:
		}
	}
}

func lockGuestStarts(system *os.Root, operation string) error {
	if err := validateNodeParent(system, bootRebootGuard, false, false); err != nil {
		return err
	}
	data, err := readMetadata(system, bootRebootGuard, 65)
	if errors.Is(err, os.ErrNotExist) {
		return writeBootstrapConstant(system, bootRebootGuard, operation+"\n", 0600, operation)
	}
	if err != nil || string(data) != operation+"\n" {
		return errors.Join(err, errors.New("another restart has reserved guest startup"))
	}
	return nil
}

func releaseGuestStarts(system *os.Root, operation string) error {
	data, err := readMetadata(system, bootRebootGuard, 65)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || string(data) != operation+"\n" {
		return errors.Join(err, errors.New("the guest startup guard changed"))
	}
	if err := revokeGuestRestart(system, operation); err != nil {
		return err
	}
	return system.Remove(bootRebootGuard)
}

func markRebootFailed(system *os.Root, request BootNodeUpdate, reason string) error {
	request.State, request.Error = "reboot_failed", reason
	return errors.Join(saveBootUpdate(system, request), releaseGuestStarts(system, request.OperationID))
}

func checkSealedGuestWorkloads(ctx context.Context, system *os.Root) error {
	if err := checkBootGuestGuards(system); err != nil {
		return err
	}
	return checkRebootWorkloads(ctx)
}

func checkRebootWorkloads(ctx context.Context) error {
	if err := backup.CheckNativeBackupTransfers(); err != nil {
		if errors.Is(err, backup.ErrBusy) {
			return ErrBootBackupActive
		}
		return errors.Join(errors.New("could not confirm the state of backup transfers"), err)
	}
	options := []string{"--no-pager", "--no-legend", "--plain"}
	patterns := make([]string, len(bootGuestUnits))
	for index, kind := range bootGuestUnits {
		patterns[index] = kind + "*.service"
	}
	// See pending jobs before active units. Newly queued starts must pass the
	// runtime guard, and a job that already started will appear as an active unit.
	for _, flags := range [][]string{{"list-jobs"}, {"list-units", "--type=service", "--state=active,activating,reloading,deactivating"}} {
		args := append(append(append([]string{}, options...), flags...), patterns...)
		output, err := exec.CommandContext(ctx, "/usr/bin/systemctl", args...).Output()
		if err != nil {
			return errors.New("could not confirm the state of systemd guest workloads")
		}
		if len(strings.TrimSpace(string(output))) != 0 {
			return ErrBootGuestsActive
		}
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		exe, err := os.Readlink("/proc/" + entry.Name() + "/exe")
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return errors.New("could not confirm whether other guest processes are running")
		}
		name := strings.TrimSuffix(path.Base(exe), " (deleted)")
		if strings.HasPrefix(name, "qemu-system-") || name == "qemu-kvm" || name == "lxc-start" || name == "lxc-execute" {
			return ErrBootGuestsActive
		}
	}
	return nil
}
