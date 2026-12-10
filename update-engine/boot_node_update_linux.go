package update

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"time"
)

// ScheduleBootNodeUpdate approves a prepared transaction for the next boot.
// The caller remains responsible for regular host shutdown and guest evacuation.
func ScheduleBootNodeUpdate(ctx context.Context, planID, channel string, replaceConfig bool) (BootNodeUpdate, error) {
	if !ValidID(planID) || !ValidChannel(channel) {
		return BootNodeUpdate{}, errors.New("provide the approved node plan ID and release channel")
	}
	system, unlock, err := lockBootUpdateRoot()
	if err != nil {
		return BootNodeUpdate{}, err
	}
	defer unlock()
	return scheduleBootNode(ctx, system, planID, channel, replaceConfig, "")
}

// ControlBootNodeUpdate applies one conditional command from the management
// job engine. An old request can never re-arm a changed reservation.
func ControlBootNodeUpdate(ctx context.Context, input BootNodeCommand) (BootNodeUpdate, error) {
	if !input.Valid() {
		return BootNodeUpdate{}, errors.New("invalid boot update command")
	}
	system, unlock, err := lockBootUpdateRoot()
	if err != nil {
		return BootNodeUpdate{}, err
	}
	defer unlock()
	return controlBootNodeUpdate(ctx, system, input)
}

func controlBootNodeUpdate(ctx context.Context, system *os.Root, input BootNodeCommand) (BootNodeUpdate, error) {
	current, err := readBootNodeStatus(system)
	if err != nil {
		return BootNodeUpdate{}, err
	}
	if current != nil && current.OperationID == input.OperationID {
		if !input.MatchesResult(*current) {
			return BootNodeUpdate{}, ErrBootUpdateChanged
		}
		if input.Action == "reboot" && current.State == "rebooting" {
			return queueBootUpdateReboot(ctx, system, *current, input.OperationID)
		}
		return *current, nil
	}
	if ObserveBootNode(current).Revision != input.Revision {
		return BootNodeUpdate{}, ErrBootUpdateChanged
	}
	if input.Action == "cancel" || input.Action == "reboot" {
		if current == nil || current.PlanID != input.PlanID || !current.CanRestart() {
			return BootNodeUpdate{}, ErrBootUpdateChanged
		}
		if input.Action == "reboot" {
			return queueBootUpdateReboot(ctx, system, *current, input.OperationID)
		}
		return cancelBootNodeUpdate(system, input.PlanID, input.OperationID)
	}
	return scheduleBootNode(ctx, system, input.PlanID, input.Channel, input.ReplaceConfig, input.OperationID)
}

func scheduleBootNode(ctx context.Context, system *os.Root, planID, channel string, replaceConfig bool, operationID string) (BootNodeUpdate, error) {
	if _, err := system.Lstat(bootRebootGuard); !errors.Is(err, os.ErrNotExist) {
		return BootNodeUpdate{}, errors.Join(ErrHostRestartPending, err)
	}
	if err := rejectOtherUpdateTrigger(system); err != nil {
		return BootNodeUpdate{}, err
	}
	owned, exists, err := bootUpdateTrigger(system)
	if err != nil {
		return BootNodeUpdate{}, err
	}
	if exists {
		if !owned {
			return BootNodeUpdate{}, errors.New("another offline updater has reserved the next boot")
		}
		pending, err := readBootUpdate(system)
		if err != nil {
			return BootNodeUpdate{}, err
		}
		if operationID == "" && pending != nil && pending.State == "scheduled" && pending.PlanID == planID && pending.Channel == channel && pending.ReplaceConfig == replaceConfig {
			return *pending, nil
		}
		return BootNodeUpdate{}, errors.New("another BBHyper update is already scheduled")
	}
	marker, err := pendingOfflinePlan(system)
	if err != nil {
		return BootNodeUpdate{}, err
	}
	if marker != "" && marker != planID {
		return BootNodeUpdate{}, errors.New("resolve the interrupted offline update first")
	}
	if err := validateNodeParent(system, bootUpdateRequest, false, false); err != nil {
		return BootNodeUpdate{}, err
	}
	keys, err := loadBootUpdateTrust(system)
	if err != nil {
		return BootNodeUpdate{}, err
	}
	store, err := openNodeStore(bootUpdateDirectory)
	if err != nil {
		return BootNodeUpdate{}, err
	}
	defer store.Close()
	stage, err := openPreparedNode(store, planID)
	if err != nil {
		return BootNodeUpdate{}, err
	}
	defer stage.Close()
	plan, err := verifyOfflinePlan(ctx, stage, planID, channel, keys)
	if err != nil {
		return BootNodeUpdate{}, err
	}
	current, err := readNodeVersion(system, plan.Manifest)
	if err != nil {
		return BootNodeUpdate{}, err
	}
	if marker == "" && current == plan.Manifest.Version {
		return BootNodeUpdate{}, errors.New("this node already has the requested version")
	}
	if current != plan.InstalledVersion && current != plan.Manifest.Version {
		return BootNodeUpdate{}, errors.New("node version differs from the approved plan")
	}
	if err := requireConfigurationApproval(plan, replaceConfig); err != nil {
		return BootNodeUpdate{}, err
	}
	if err := checkOfflineFiles(ctx, nodeInstallSystem{Root: system, boot: true}, plan, marker != "", current == plan.Manifest.Version); err != nil {
		return BootNodeUpdate{}, err
	}
	boot, err := currentBootID()
	if err != nil {
		return BootNodeUpdate{}, err
	}
	support, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := exec.CommandContext(support, "/usr/bin/systemctl", "is-enabled", "--quiet", "system-update-cleanup.service").Run(); err != nil {
		return BootNodeUpdate{}, errors.New("systemd must provide its offline update cleanup service")
	}
	if err := installBootUpdateUnit(ctx, system); err != nil {
		return BootNodeUpdate{}, err
	}
	request := BootNodeUpdate{PlanID: planID, Channel: channel, Version: plan.Manifest.Version, State: "scheduled",
		ScheduledBoot: boot, ReplaceConfig: replaceConfig, OperationID: operationID}
	if err := saveBootUpdate(system, request); err != nil {
		return BootNodeUpdate{}, err
	}
	if err := createBootUpdateTrigger(system); err != nil {
		return BootNodeUpdate{}, err
	}
	return request, nil
}

// ApplyBootNodeUpdate is the entry point of the BBHyper systemd update service.
func ApplyBootNodeUpdate(ctx context.Context) error {
	system, unlock, err := lockBootUpdateRoot()
	if err != nil {
		return err
	}
	defer unlock()
	owned, _, err := bootUpdateTrigger(system)
	if err != nil || !owned {
		return err
	}
	if err := rejectOtherUpdateTrigger(system); err != nil {
		return err
	}
	request, err := readBootUpdate(system)
	if err != nil {
		return err
	}
	if request == nil || (!request.CanRestart() && request.State != "rebooting") {
		return errors.New("there is no approved BBHyper update for this boot")
	}
	if err := requireSystemUpdateBoot(ctx, request.ScheduledBoot); err != nil {
		return err
	}
	keys, applyErr := loadBootUpdateTrust(system)
	if applyErr == nil {
		_, applyErr = updateOfflineNode(ctx, nodeInstallSystem{Root: system, boot: true}, bootUpdateDirectory,
			request.PlanID, request.Channel, keys, request.ReplaceConfig, false)
	}
	request.State = "installed"
	request.Error = ""
	if applyErr != nil {
		request.State = "failed"
		request.Error = applyErr.Error()
		if marker, err := pendingOfflinePlan(system); err != nil || marker != "" {
			request.State = "recovery_required"
		}
	} else {
		// Run the helper from the installed, verified release. Start it before
		// systemd clears the offline reservation and reboots into GRUB.
		refresh, cancel := context.WithTimeout(ctx, 60*time.Second)
		cmd := exec.CommandContext(refresh, "/usr/lib/bbhyper/bbhyper-release", "refresh-host-boot-menu")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			slog.Warn("host boot menu refresh will be retried on normal startup", "error", err)
		}
		cancel()
	}
	// system-update-cleanup.service runs after this unit. It clears the trigger
	// and reboots once the result has been recorded, even if installation fails.
	return errors.Join(applyErr, saveBootUpdate(system, *request))
}

// RefreshHostBootMenu only updates the installed GRUB presentation.
func RefreshHostBootMenu(ctx context.Context) error {
	if os.Geteuid() != 0 {
		return errors.New("refreshing the host boot menu requires root")
	}
	cmd := exec.CommandContext(ctx, "/usr/lib/bbhyper/bbhyper-init", "--refresh-host-boot-menu")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

func requireSystemUpdateBoot(ctx context.Context, scheduledBoot string) error {
	current, err := currentBootID()
	if err != nil {
		return err
	}
	unit, err := os.Readlink("/run/systemd/generator.early/default.target")
	if err != nil || (unit != "/usr/lib/systemd/system/system-update.target" && unit != "/lib/systemd/system/system-update.target") || current == scheduledBoot {
		return errors.New("the update can only run on a new boot into systemd's update target")
	}
	groups, err := os.ReadFile("/proc/self/cgroup")
	if err != nil || !strings.Contains("\n"+string(groups), "\n0::/system.slice/"+bootUpdateUnit+"\n") {
		return errors.New("the update must run in the BBHyper systemd update service")
	}
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	err = exec.CommandContext(check, "/usr/bin/systemctl", "is-active", "--quiet", "multi-user.target", "graphical.target",
		"bbh-manager.service", "bbh-agent.service", remoteAgentUnit, "bbhyper-vm@*.service", "bbhyper-container@*.service",
		"bbhyper-vm-import@*.service", "bbhyper-vm-export@*.service", "bbhyper-guest-filesystem@*.service", snapshotRestoreUnit+"*.service",
		backupVerifyUnit+"*.service", backupOffsiteVerifyUnit+"*.service", backupRetentionUnit+"*.service", "bbhyper-backup-create@*.service",
		backupRestoreUnit+"*.service", backupDiskRestoreUnit+"*.service", backupDiskRestoreStorageUnit+"*.service",
		backupRestoreOffsiteUnit+"*.service", backupRestoreFetchUnit+"*.service",
		backupDiskRestoreOffsiteUnit+"*.service", backupDiskRestoreFetchUnit+"*.service",
		backupFilePrepareUnit+"*.service",
		"bbhyper-backup-check@*.service", "bbhyper-backup-copy@*.service", vmLocalReplicationUnit+"*.service",
		"bbhyper-backup-copy-remote@*.service", "bbhyper-backup-check-fetch@*.service", "bbhyper-backup-check-remote@*.service").Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || (exit.ExitCode() != 3 && exit.ExitCode() != 4) {
		return errors.New("could not establish that BBHyper and its workloads are offline in the update target")
	}
	return nil
}
