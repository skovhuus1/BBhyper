package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
)

type PowerInput struct {
	OperationID string              `json:"operationId"`
	Action      compute.PowerAction `json:"action"`
}

func (input PowerInput) Valid() bool {
	return ValidID(input.OperationID) && input.Action.Target() != ""
}

type powerReceipt struct {
	VMID              string              `json:"vmId"`
	Action            compute.PowerAction `json:"action"`
	State             string              `json:"state,omitempty"`
	ErrorCode         string              `json:"errorCode,omitempty"`
	ShutdownRequested bool                `json:"shutdownRequested,omitempty"`
}

type ShutdownProgress struct {
	Accepted  bool `json:"accepted"`
	Requested bool `json:"requested"`
}

func (l Linux) PowerVM(ctx context.Context, id string, input PowerInput) (VMResult, error) {
	if !ValidID(id) || !input.Valid() {
		return VMResult{}, VMError{"invalid_vm_power"}
	}
	if runtime.GOOS != "linux" {
		return VMResult{}, VMError{"compute_unavailable"}
	}
	if retired, err := compute.DefinitionRetired(compute.DefinitionsDir, id); err != nil {
		return VMResult{}, err
	} else if retired {
		return VMResult{}, VMError{"vm_retired"}
	}
	if _, err := compute.Load(compute.DefinitionsDir, id); errors.Is(err, os.ErrNotExist) {
		return VMResult{}, VMError{"vm_not_found"}
	} else if err != nil {
		return VMResult{}, err
	}
	return powerWithReceipt(ctx, filepath.Join(compute.DefinitionsDir, ".power"), id, input, compute.PowerState, compute.ChangePowerWithShutdownNotice)
}

func (l Linux) ShutdownProgress(_ context.Context, id string, input PowerInput) (ShutdownProgress, error) {
	if !ValidID(id) || !input.Valid() || input.Action != compute.PowerShutdown {
		return ShutdownProgress{}, VMError{"invalid_vm_power"}
	}
	data, err := os.ReadFile(filepath.Join(compute.DefinitionsDir, ".power", input.OperationID+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return ShutdownProgress{}, nil
	}
	if err != nil {
		return ShutdownProgress{}, err
	}
	var receipt powerReceipt
	if json.Unmarshal(data, &receipt) != nil || receipt.VMID != id || receipt.Action != input.Action {
		return ShutdownProgress{}, VMError{"vm_power_conflict"}
	}
	return ShutdownProgress{Accepted: true, Requested: receipt.ShutdownRequested}, nil
}

// The agent serializes requests through the VM operation slot. The receipt must
// be on stable storage before any action can reach systemd or QMP.
func powerWithReceipt(ctx context.Context, dir, id string, input PowerInput,
	observe func(context.Context, string) (string, error), change func(context.Context, string, compute.PowerAction, func()) (string, error),
) (VMResult, error) {
	if err := os.Mkdir(dir, 0700); err == nil {
		if err := compute.SyncDefinitions(filepath.Dir(dir)); err != nil {
			return VMResult{}, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return VMResult{}, err
	}
	filename := filepath.Join(dir, input.OperationID+".json")
	receipt := powerReceipt{VMID: id, Action: input.Action}
	data, err := os.ReadFile(filename)
	switch {
	case err == nil:
		if err := json.Unmarshal(data, &receipt); err != nil {
			return VMResult{}, VMError{"vm_power_unknown"}
		}
		if receipt.VMID != id || receipt.Action != input.Action {
			return VMResult{}, VMError{"vm_power_conflict"}
		}
		if receipt.ErrorCode != "" {
			return VMResult{}, VMError{receipt.ErrorCode}
		}
		if receipt.State == "" {
			// A running VM does not prove that a reset occurred. Never repeat an
			// unacknowledged reset or another possibly completed action.
			state, err := observe(ctx, id)
			if err != nil || input.Action == compute.PowerReboot || state != input.Action.Target() {
				return VMResult{}, VMError{"vm_power_unknown"}
			}
			receipt.State = state
			if err := saveOperationRecord(filename, receipt); err != nil {
				return VMResult{}, VMError{"vm_power_unknown"}
			}
		}
	case errors.Is(err, os.ErrNotExist):
		if ctx.Err() != nil {
			return VMResult{}, ctx.Err()
		}
		if err := saveOperationRecord(filename, receipt); err != nil {
			return VMResult{}, err
		}
		state, err := change(ctx, id, input.Action, func() {
			receipt.ShutdownRequested = true
			// A temporary progress recording failure must not resend or
			// interrupt the guest shutdown. The final receipt is still required.
			_ = saveOperationRecord(filename, receipt)
		})
		switch code := vmStartCapacityCode(err); {
		case code != "":
			receipt.ErrorCode = code
		case errors.Is(err, compute.ErrPowerState):
			receipt.ErrorCode = "vm_power_state"
		case errors.Is(err, compute.ErrShutdownTimeout):
			receipt.ErrorCode = "vm_shutdown_timeout"
		case errors.Is(err, compute.ErrShutdownProtected):
			receipt.ErrorCode = "vm_shutdown_protected"
		case errors.Is(err, cluster.ErrOwnershipRecoveryHeld):
			receipt.ErrorCode = "vm_ownership_recovery_held"
		case errors.Is(err, compute.ErrVMOwnership):
			receipt.ErrorCode = "vm_ownership_unconfirmed"
		case errors.Is(err, compute.ErrVMBackupReplacementInProgress):
			receipt.ErrorCode = "backup_restore_replacement_in_progress"
		case errors.Is(err, compute.ErrDataDiskResizeInProgress):
			receipt.ErrorCode = "vm_data_disk_resize_in_progress"
		case errors.Is(err, compute.ErrDataDiskRemovalInProgress):
			receipt.ErrorCode = "vm_data_disk_remove_in_progress"
		case errors.Is(err, compute.ErrVMStorageMoveInProgress):
			receipt.ErrorCode = "vm_storage_move_in_progress"
		case err != nil || state != input.Action.Target():
			return VMResult{}, VMError{"vm_power_unknown"}
		default:
			receipt.State = state
		}
		if err := saveOperationRecord(filename, receipt); err != nil {
			return VMResult{}, VMError{"vm_power_unknown"}
		}
		if receipt.ErrorCode != "" {
			return VMResult{}, VMError{receipt.ErrorCode}
		}
	default:
		return VMResult{}, err
	}
	if receipt.State != input.Action.Target() {
		return VMResult{}, VMError{"vm_power_unknown"}
	}
	return VMResult{ID: id, State: domainState(receipt.State)}, nil
}

func (c *Client) ShutdownProgress(ctx context.Context, agentID, id string, input PowerInput) (ShutdownProgress, error) {
	if !ValidID(agentID) || !ValidID(id) || !input.Valid() || input.Action != compute.PowerShutdown {
		return ShutdownProgress{}, VMError{"invalid_vm_power"}
	}
	var result ShutdownProgress
	err := c.jsonOperation(ctx, agentID, "/v1/vms/"+id+"/shutdown-progress", input, &result)
	if err == nil && result.Requested && !result.Accepted {
		err = ErrProtocol
	}
	return result, err
}

func saveOperationRecord(path string, receipt any) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".operation-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := json.NewEncoder(f).Encode(receipt); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return compute.SyncDefinitions(dir)
}

func (c *Client) PowerVM(ctx context.Context, agentID, id string, input PowerInput) (VMResult, error) {
	if !ValidID(id) || !ValidID(agentID) || !input.Valid() {
		return VMResult{}, VMError{"invalid_vm_power"}
	}
	result, err := c.vmOperation(ctx, agentID, id, "/v1/vms/"+id+"/power", input, false)
	if err == nil && result.State != domainState(input.Action.Target()) {
		return VMResult{}, ErrProtocol
	}
	return result, err
}
