package agent

import (
	"context"
	"errors"
	"os"
	"runtime"

	"virtualization-platform/compute-engine"
)

type DiskLimitsChange struct {
	Revision string             `json:"revision"`
	Limits   compute.DiskLimits `json:"diskLimits"`
}

func (input DiskLimitsChange) Valid() bool {
	return compute.ValidMediaDigest(input.Revision) && input.Limits.Valid()
}

type DiskLimitsInput struct {
	OperationID string `json:"operationId"`
	DiskLimitsChange
}

func (input DiskLimitsInput) Valid() bool {
	return ValidID(input.OperationID) && input.DiskLimitsChange.Valid()
}

type DiskLimitsResult struct {
	ID       string             `json:"id"`
	Revision string             `json:"revision"`
	Limits   compute.DiskLimits `json:"diskLimits"`
}

func (l Linux) SetVMDiskLimits(ctx context.Context, id string, input DiskLimitsInput) (DiskLimitsResult, error) {
	if !ValidID(id) || !input.Valid() {
		return DiskLimitsResult{}, VMError{"invalid_vm_disk_limits"}
	}
	if runtime.GOOS != "linux" {
		return DiskLimitsResult{}, VMError{"compute_unavailable"}
	}
	var result DiskLimitsResult
	err := compute.WithDefinitionLock(ctx, compute.DefinitionsDir, true, func() error {
		var err error
		result, err = changeDiskLimits(ctx, compute.DefinitionsDir, id, input, compute.SetSystemDiskLimits)
		return err
	})
	return result, err
}

func changeDiskLimits(ctx context.Context, dir, id string, input DiskLimitsInput,
	apply func(context.Context, compute.Definition, compute.DiskLimits) error,
) (DiskLimitsResult, error) {
	if retired, err := compute.DefinitionRetired(dir, id); err != nil {
		return DiskLimitsResult{}, err
	} else if retired {
		return DiskLimitsResult{}, VMError{"vm_retired"}
	}
	vm, err := compute.Load(dir, id)
	if errors.Is(err, os.ErrNotExist) {
		return DiskLimitsResult{}, VMError{"vm_not_found"}
	}
	if err != nil {
		return DiskLimitsResult{}, err
	}
	if vm.LastDiskLimitsID == input.OperationID {
		if vm.DiskLimits != input.Limits {
			return DiskLimitsResult{}, VMError{"vm_disk_limits_conflict"}
		}
		return DiskLimitsResult{ID: id, Revision: vm.Revision(), Limits: vm.DiskLimits}, compute.SyncDefinitions(dir)
	}
	if vm.Revision() != input.Revision {
		return DiskLimitsResult{}, VMError{"vm_revision_changed"}
	}
	if err := ensureVMStorageMoveIdle(dir, id); err != nil {
		return DiskLimitsResult{}, err
	}
	err = apply(ctx, vm, input.Limits)
	switch {
	case errors.Is(err, compute.ErrDiskLimitsUnsupported):
		return DiskLimitsResult{}, VMError{"vm_disk_limits_unsupported"}
	case err != nil:
		return DiskLimitsResult{}, VMError{"vm_disk_limits_unknown"}
	}
	vm.DiskLimits, vm.LastDiskLimitsID = input.Limits, input.OperationID
	if err := compute.CommitEdit(dir, vm); err != nil {
		return DiskLimitsResult{}, VMError{"vm_disk_limits_unknown"}
	}
	return DiskLimitsResult{ID: id, Revision: vm.Revision(), Limits: vm.DiskLimits}, nil
}

func (c *Client) SetVMDiskLimits(ctx context.Context, agentID, id string, input DiskLimitsInput) (DiskLimitsResult, error) {
	if !ValidID(agentID) || !ValidID(id) || !input.Valid() {
		return DiskLimitsResult{}, VMError{"invalid_vm_disk_limits"}
	}
	var result DiskLimitsResult
	err := c.jsonOperation(ctx, agentID, "/v1/vms/"+id+"/disk-limits", input, &result)
	if err == nil && (result.ID != id || result.Limits != input.Limits || !compute.ValidMediaDigest(result.Revision)) {
		return DiskLimitsResult{}, ErrProtocol
	}
	return result, err
}
