package agent

import (
	"context"
	"errors"
	"os"

	"virtualization-platform/compute-engine"
)

type UbuntuResult struct {
	Phase string `json:"phase"`
	VMResult
}

type UbuntuVerification struct{}

func (l Linux) VerifyUbuntu(ctx context.Context, id string, _ UbuntuVerification) (UbuntuResult, error) {
	machine, err := compute.Load(compute.DefinitionsDir, id)
	if errors.Is(err, os.ErrNotExist) {
		return UbuntuResult{}, VMError{"vm_not_found"}
	}
	if err != nil {
		return UbuntuResult{}, err
	}
	if !machine.UbuntuAutoinstall {
		return UbuntuResult{}, VMError{"invalid_installation"}
	}
	if machine.FinishedInstallation.Name != "" {
		state, err := compute.State(ctx, compute.SocketPath(id))
		return UbuntuResult{Phase: compute.UbuntuVerified, VMResult: VMResult{ID: id, State: domainState(state.State)}}, err
	}
	phase, err := compute.UbuntuInstallation(id)
	if err != nil {
		return UbuntuResult{}, err
	}
	if phase == compute.UbuntuFailed {
		return UbuntuResult{}, VMError{"vm_autoinstall_failed"}
	}
	if phase == compute.UbuntuGuestFailed {
		return UbuntuResult{}, VMError{"vm_autoinstall_verification"}
	}
	if phase != compute.UbuntuVerified {
		stopped, err := compute.UbuntuServiceFailed(ctx, id, phase)
		if errors.Is(err, compute.ErrDiskCapacity) {
			return UbuntuResult{}, VMError{"vm_disk_capacity"}
		}
		if err != nil {
			return UbuntuResult{}, err
		}
		if stopped {
			return UbuntuResult{}, VMError{"vm_autoinstall_interrupted"}
		}
		return UbuntuResult{Phase: phase, VMResult: VMResult{ID: id, State: "starting"}}, nil
	}
	result, err := l.FinishInstallation(ctx, id, FinishInstallationInput{ISOAttachment: machine.AttachedISO()})
	return UbuntuResult{Phase: compute.UbuntuVerified, VMResult: result}, err
}

func (c *Client) VerifyUbuntu(ctx context.Context, agentID, id string) (UbuntuResult, error) {
	if !ValidID(agentID) || !ValidID(id) {
		return UbuntuResult{}, VMError{"invalid_installation"}
	}
	var result UbuntuResult
	if err := c.jsonOperation(ctx, agentID, "/v1/vms/"+id+"/verify-ubuntu-install", UbuntuVerification{}, &result); err != nil {
		return UbuntuResult{}, err
	}
	if result.ID != id {
		return UbuntuResult{}, ErrProtocol
	}
	switch result.Phase {
	case compute.UbuntuReady, compute.UbuntuInstalling, compute.UbuntuBooting:
		if result.State == "starting" {
			return result, nil
		}
	case compute.UbuntuVerified:
		switch result.State {
		case "stopped", "running", "suspended", "stopping", "crashed", "unknown":
			return result, nil
		}
	}
	return UbuntuResult{}, ErrProtocol
}
