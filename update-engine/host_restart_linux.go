package update

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"
)

const hostRestartState = "var/lib/bbhyper/update-transactions/.host-restart.json"
const hostRestartUnitPrefix = "bbh-host-restart-"

// HostRestartBootID identifies the actual Linux boot, including after an agent restart.
func HostRestartBootID() string {
	boot, _ := currentBootID()
	return boot
}

// HostRestartStatus reports the last accepted operation, with the boot that confirmed it.
func HostRestartStatus(bootID string) (*HostRestartReceipt, error) {
	system, err := os.OpenRoot("/")
	if err != nil {
		return nil, err
	}
	defer system.Close()
	return observeHostRestart(system, bootID)
}

func observeHostRestart(system *os.Root, bootID string) (*HostRestartReceipt, error) {
	prior, err := readHostRestart(system)
	if prior != nil && prior.BootID != bootID {
		switch prior.State {
		case "requested":
			prior.State, prior.NewBootID = "completed", bootID
		case "scheduled":
			prior.State, prior.Code = "failed", "host_restart_failed"
		}
	}
	return prior, err
}

func readHostRestart(system *os.Root) (*HostRestartReceipt, error) {
	if err := validateNodeParent(system, hostRestartState, false, false); err != nil {
		return nil, err
	}
	info, err := system.Lstat(hostRestartState)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	uid, gid := nodeOwner(info)
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || uid != 0 || gid != 0 {
		return nil, errors.New("host restart state is not a private root file")
	}
	data, err := readMetadata(system, hostRestartState, 1024)
	if err != nil {
		return nil, err
	}
	var receipt HostRestartReceipt
	if json.Unmarshal(data, &receipt) != nil || !receipt.Valid() || receipt.State == "completed" {
		return nil, errors.New("invalid host restart state")
	}
	return &receipt, nil
}

func saveHostRestart(system *os.Root, receipt HostRestartReceipt) error {
	data, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	return writeOfflineConstant(system, hostRestartState, string(data)+"\n", 0600)
}

func requireNoUpdateReservation(system *os.Root) error {
	_, exists, err := bootUpdateTrigger(system)
	if err != nil {
		return err
	}
	marker, err := pendingOfflinePlan(system)
	if err != nil {
		return err
	}
	if exists || marker != "" || rejectOtherUpdateTrigger(system) != nil {
		return ErrHostRestartUpdate
	}
	return nil
}

// ControlHostRestart accepts an operation bound to the host's current boot.
// Replaying an accepted operation only reads its receipt.
func ControlHostRestart(ctx context.Context, input HostRestartCommand) (HostRestartReceipt, error) {
	if !input.Valid() {
		return HostRestartReceipt{}, ErrHostRestartChanged
	}
	system, unlock, err := lockBootUpdateRoot()
	if err != nil {
		return HostRestartReceipt{}, err
	}
	defer unlock()
	bootID, err := currentBootID()
	if err != nil {
		return HostRestartReceipt{}, err
	}
	prior, err := observeHostRestart(system, bootID)
	if err != nil {
		return HostRestartReceipt{}, err
	}
	if prior != nil && prior.BootID == bootID {
		if err := settleInterruptedHostRestart(ctx, system, prior); err != nil {
			return HostRestartReceipt{}, err
		}
	}
	if prior != nil && prior.HostRestartCommand == input {
		return *prior, nil
	}
	if input.BootID != bootID || (prior != nil && prior.OperationID == input.OperationID) {
		return HostRestartReceipt{}, ErrHostRestartChanged
	}
	if prior != nil && (prior.State == "scheduled" || prior.State == "requested") {
		return HostRestartReceipt{}, ErrHostRestartPending
	}
	if err := requireNoUpdateReservation(system); err != nil {
		return HostRestartReceipt{}, err
	}
	if err := checkBootGuestGuards(system); err != nil {
		return HostRestartReceipt{}, err
	}
	if err := exec.CommandContext(ctx, "/usr/bin/systemctl", "daemon-reload").Run(); err != nil {
		return HostRestartReceipt{}, err
	}
	unit := hostRestartUnitPrefix + input.OperationID
	arm, stop := context.WithTimeout(ctx, 20*time.Second)
	err = exec.CommandContext(arm, "/usr/bin/systemd-run", "--quiet", "--collect", "--unit="+unit,
		"--on-active=8s", "--timer-property=AccuracySec=1s", "/usr/lib/bbhyper/bbhyper-release",
		"run-host-restart", "--operation", input.OperationID).Run()
	stop()
	if err != nil && !rebootUnitActive(context.WithoutCancel(ctx), unit) {
		return HostRestartReceipt{}, err
	}
	// Arm the timer first so an interruption before persisting approval can
	// still release the runtime guest guard. It cannot authorize a reboot.
	approved := false
	defer func() {
		if !approved {
			_ = releaseGuestStarts(system, input.OperationID)
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = exec.CommandContext(cleanup, "/usr/bin/systemctl", "--no-block", "stop", unit+".timer").Run()
		}
	}()
	if err := lockGuestStarts(system, input.OperationID); err != nil {
		return HostRestartReceipt{}, err
	}
	if err := checkRebootWorkloads(ctx); err != nil {
		return HostRestartReceipt{}, err
	}
	receipt := HostRestartReceipt{HostRestartCommand: input, ApprovedAt: time.Now().UTC(), State: "scheduled"}
	if err := saveHostRestart(system, receipt); err != nil {
		return HostRestartReceipt{}, err
	}
	approved = true
	return receipt, nil
}

func settleInterruptedHostRestart(ctx context.Context, system *os.Root, receipt *HostRestartReceipt) error {
	if (receipt.State != "requested" && receipt.State != "scheduled") || time.Since(receipt.ApprovedAt) < 90*time.Second {
		return nil
	}
	probe, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	state, _ := exec.CommandContext(probe, "/usr/bin/systemctl", "is-system-running").Output()
	switch strings.TrimSpace(string(state)) {
	case "running", "degraded":
	default:
		return nil
	}
	unit := hostRestartUnitPrefix + receipt.OperationID
	// A retry may clear the guard only after PID 1 confirms there is no
	// executing restart service or shutdown transaction on the same boot.
	targets := []string{unit + ".timer", unit + ".service", "reboot.target", "shutdown.target", "poweroff.target", "kexec.target"}
	for _, args := range [][]string{
		{"list-jobs", "--no-legend", "--no-pager"},
		{"list-units", "--no-legend", "--no-pager", "--state=active,activating,reloading,deactivating"},
	} {
		output, err := exec.CommandContext(probe, "/usr/bin/systemctl", append(args, targets...)...).Output()
		if err != nil || len(strings.TrimSpace(string(output))) != 0 {
			return nil
		}
	}
	if err := releaseGuestStarts(system, receipt.OperationID); err != nil {
		return err
	}
	receipt.State, receipt.Code = "failed", "host_restart_failed"
	return saveHostRestart(system, *receipt)
}

// RunApprovedHostRestart is called by the authorizing boot's transient timer.
func RunApprovedHostRestart(ctx context.Context, operation string) error {
	groups, err := os.ReadFile("/proc/self/cgroup")
	if !validBootID(operation) || err != nil ||
		!strings.Contains("\n"+string(groups), "\n0::/system.slice/"+hostRestartUnitPrefix+operation+".service\n") {
		return errors.New("the host restart must run in its approved system service")
	}
	wait, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	system, unlock, err := waitBootUpdateRoot(wait)
	if err != nil {
		return err
	}
	defer unlock()
	receipt, err := readHostRestart(system)
	if err != nil {
		return errors.Join(err, releaseGuestStarts(system, operation))
	}
	if receipt == nil || receipt.OperationID != operation {
		return errors.Join(ErrHostRestartChanged, releaseGuestStarts(system, operation))
	}
	if receipt.State != "scheduled" {
		return ErrHostRestartChanged
	}
	fail := func(code string, cause error) error {
		receipt.State, receipt.Code = "failed", code
		return errors.Join(cause, saveHostRestart(system, *receipt), releaseGuestStarts(system, operation))
	}
	bootID, err := currentBootID()
	guard, guardErr := readMetadata(system, bootRebootGuard, 65)
	if err != nil || guardErr != nil || receipt.BootID != bootID || string(guard) != operation+"\n" {
		return fail("host_restart_failed", ErrHostRestartChanged)
	}
	if err := requireNoUpdateReservation(system); err != nil {
		return fail("host_restart_update_pending", err)
	}
	check, stop := context.WithTimeout(ctx, 25*time.Second)
	defer stop()
	if err := checkSealedGuestWorkloads(check, system); err != nil {
		switch {
		case errors.Is(err, ErrBootGuestsActive):
			return fail("host_restart_workloads_active", err)
		case errors.Is(err, ErrBootBackupActive):
			return fail("host_restart_backup_active", err)
		default:
			return fail("host_restart_failed", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return fail("host_restart_failed", err)
	}
	request, stopRequest := context.WithTimeout(ctx, 15*time.Second)
	defer stopRequest()
	return handoffHostRestart(request, system, *receipt, requestSystemReboot)
}

func handoffHostRestart(ctx context.Context, system *os.Root, receipt HostRestartReceipt, request func(context.Context) error) error {
	receipt.State = "requested"
	if err := saveHostRestart(system, receipt); err != nil {
		receipt.State, receipt.Code = "failed", "host_restart_failed"
		return errors.Join(err, saveHostRestart(system, receipt), releaseGuestStarts(system, receipt.OperationID))
	}
	if err := recordGuestRestart(system, receipt.OperationID, receipt.BootID, guestRestartDirect); err != nil {
		receipt.State, receipt.Code = "failed", "host_restart_failed"
		return errors.Join(err, saveHostRestart(system, receipt), releaseGuestStarts(system, receipt.OperationID))
	}
	if err := protectGuestRestart(ctx, system, receipt.OperationID); err != nil {
		receipt.State, receipt.Code = "failed", "host_restart_ha_guard"
		return errors.Join(err, saveHostRestart(system, receipt), releaseGuestStarts(system, receipt.OperationID))
	}
	// Shutdown can stop this service before either the command reply or a
	// follow-up query reaches it. Keep the durable handoff and startup guard.
	// A new boot confirms the request. An unchanged, idle boot is reconciled
	// separately without sending a second request.
	return request(ctx)
}
