package compute

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"

	"virtualization-platform/network-engine"
)

type PowerAction string

const (
	PowerStart     PowerAction = "start"
	PowerShutdown  PowerAction = "shutdown"
	PowerReboot    PowerAction = "reboot"
	PowerForceStop PowerAction = "force-stop"
	PowerPause     PowerAction = "pause"
	PowerResume    PowerAction = "resume"
)

var (
	ErrPowerState        = errors.New("the VM state does not permit the requested action")
	ErrShutdownTimeout   = errors.New("the guest did not shut down before the deadline")
	ErrShutdownProtected = errors.New("the VM is protected against operator shutdowns and resets")
	ErrPowerUnknown      = errors.New("the outcome of the VM action could not be verified")
)

func (a PowerAction) Target() string {
	switch a {
	case PowerStart, PowerResume, PowerReboot:
		return "running"
	case PowerShutdown, PowerForceStop:
		return "stopped"
	case PowerPause:
		return "paused"
	default:
		return ""
	}
}

func (a PowerAction) RequiresConfirmation() bool {
	return a == PowerForceStop || a == PowerReboot
}

func (a PowerAction) Permitted(state string) bool {
	if a.Target() == "" {
		return false
	}
	if state == a.Target() && a != PowerReboot {
		return true
	}
	switch a {
	case PowerStart:
		return state == "stopped" || state == "failed"
	case PowerShutdown, PowerReboot, PowerPause:
		return state == "running"
	case PowerResume:
		return state == "paused"
	case PowerForceStop:
		return true
	default:
		return false
	}
}

func PowerState(ctx context.Context, id string) (string, error) {
	if !ValidID(id) {
		return "", ErrPowerState
	}
	state, err := State(ctx, SocketPath(id))
	if err == nil && state.State != "stopped" {
		return state.State, nil
	}
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	output, err := exec.CommandContext(probe, "/usr/bin/systemctl", "show", "--property=ActiveState", "--value", "bbhyper-vm@"+id+".service").Output()
	if err != nil {
		return "", err
	}
	switch strings.TrimSpace(string(output)) {
	case "inactive":
		return "stopped", nil
	case "failed":
		return "failed", nil
	default:
		return "unknown", nil
	}
}

// ChangePower only returns success when the resulting runtime state was observed.
func ChangePower(ctx context.Context, id string, action PowerAction) (string, error) {
	return changePowerWithDefinition(ctx, DefinitionsDir, id, action, changePower)
}

// ChangePowerWithShutdownNotice reports when QEMU accepts a guest shutdown,
// before waiting for the guest to stop. It has no effect on other actions.
func ChangePowerWithShutdownNotice(ctx context.Context, id string, action PowerAction, requested func()) (string, error) {
	return changePowerWithDefinition(ctx, DefinitionsDir, id, action, func(ctx context.Context, vmID string, action PowerAction) (string, error) {
		return changePowerWithNotice(ctx, vmID, action, requested)
	})
}

func changePowerWithDefinition(ctx context.Context, definitions, id string, action PowerAction,
	apply func(context.Context, string, PowerAction) (string, error),
) (string, error) {
	if action.Target() == "" || !ValidID(id) {
		return "", ErrPowerState
	}
	var state string
	err := WithDefinitionLock(ctx, definitions, false, func() error {
		if err := EnsureVMStorageMoveIdle(definitions, id); err != nil {
			// A stopped guest can reconcile a data disk growth from the
			// image even when its QMP monitor stopped responding.
			if !errors.Is(err, ErrDataDiskResizeInProgress) || (action != PowerShutdown && action != PowerForceStop) {
				return err
			}
		}
		if action == PowerShutdown || action == PowerForceStop || action == PowerReboot {
			definition, err := Load(definitions, id)
			if err != nil {
				return err
			}
			if definition.Protection.Shutdown {
				return ErrShutdownProtected
			}
		}
		var err error
		state, err = apply(ctx, id, action)
		return err
	})
	return state, err
}

func changePower(ctx context.Context, id string, action PowerAction) (string, error) {
	return changePowerWithNotice(ctx, id, action, nil)
}

func changePowerWithNotice(ctx context.Context, id string, action PowerAction, requested func()) (string, error) {
	state, err := PowerState(ctx, id)
	if err != nil && action != PowerForceStop {
		return "", ErrPowerUnknown
	}
	if !action.Permitted(state) {
		return "", ErrPowerState
	}
	if state == action.Target() && action != PowerReboot {
		return state, nil
	}
	if action == PowerStart || action == PowerResume || action == PowerReboot {
		if armed, e := checkpointPending(id); e != nil || armed {
			return "", ErrFailoverState
		}
		definition, err := Load(DefinitionsDir, id)
		if err != nil {
			return "", err
		}
		if err := CheckVMOwnership(ctx, definition); err != nil {
			return "", err
		}
	}
	switch action {
	case PowerStart:
		err = Start(ctx, id)
		var nested NestedVirtualizationError
		if errors.Is(err, ErrDiskCapacity) || errors.Is(err, ErrVMHAReserve) || errors.Is(err, ErrVMHAAdmissionUnavailable) ||
			errors.Is(err, network.ErrGuestPolicyUnavailable) || errors.Is(err, ErrVMCPUPolicyUnavailable) || errors.Is(err, ErrVMNICModelUnavailable) ||
			errors.As(err, &nested) {
			return "", err
		}
	case PowerForceStop:
		systemdAction := "stop"
		if state == "failed" {
			systemdAction = "reset-failed"
		}
		err = exec.CommandContext(ctx, "/usr/bin/systemctl", systemdAction, "bbhyper-vm@"+id+".service").Run()
	case PowerReboot:
		err = resetGuest(ctx, SocketPath(id))
	case PowerShutdown:
		definition, loadErr := Load(DefinitionsDir, id)
		if loadErr != nil || !tryGuestAgentShutdown(ctx, definition, SocketPath(id)) {
			err = Apply(ctx, SocketPath(id), string(action))
		}
	default:
		err = Apply(ctx, SocketPath(id), string(action))
	}
	if err != nil {
		return "", ErrPowerUnknown
	}
	wait := 4 * time.Second
	if action == PowerShutdown {
		if requested != nil {
			requested()
		}
		wait = 22 * time.Second
	}
	deadline, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		if state, err := PowerState(deadline, id); err == nil && state == action.Target() {
			return state, nil
		}
		select {
		case <-deadline.Done():
			if action == PowerShutdown && ctx.Err() == nil {
				return "", ErrShutdownTimeout
			}
			return "", ErrPowerUnknown
		case <-ticker.C:
		}
	}
}

func resetGuest(ctx context.Context, socket string) error {
	return withMonitor(ctx, socket, func(monitor *qmp) error {
		monitor.watchReset = true
		if err := monitor.call("system_reset", nil); err != nil {
			return err
		}
		for !monitor.sawReset {
			if _, err := monitor.readReply(); err != nil {
				return err
			}
		}
		return nil
	})
}
