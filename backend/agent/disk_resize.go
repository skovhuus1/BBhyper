package agent

import (
	"context"
	"errors"
	"os"
	"runtime"

	"virtualization-platform/compute-engine"
	"virtualization-platform/storage-engine"
)

type DiskResize struct {
	Revision string `json:"revision"`
	DiskGiB  uint64 `json:"diskGiB"`
}

func (input DiskResize) Valid() bool {
	return compute.ValidMediaDigest(input.Revision) && compute.ValidDiskGiB(input.DiskGiB)
}

type DiskResizeInput struct {
	OperationID string `json:"operationId"`
	DiskResize
}

func (input DiskResizeInput) Valid() bool {
	return ValidID(input.OperationID) && input.DiskResize.Valid()
}

type DiskResizeResult struct {
	ID       string `json:"id"`
	Revision string `json:"revision"`
	DiskGiB  uint64 `json:"diskGiB"`
}

func (l Linux) ResizeVMDisk(ctx context.Context, id string, input DiskResizeInput) (DiskResizeResult, error) {
	if !ValidID(id) || !input.Valid() {
		return DiskResizeResult{}, VMError{"invalid_vm_disk_resize"}
	}
	if runtime.GOOS != "linux" {
		return DiskResizeResult{}, VMError{"compute_unavailable"}
	}
	dir := compute.DefinitionsDir
	var result DiskResizeResult
	err := compute.WithDefinitionLock(ctx, dir, true, func() error {
		var err error
		result, err = resizeVMDefinition(ctx, dir, id, input, compute.ResizeSystemDisk)
		return err
	})
	return result, err
}

func resizeVMDefinition(ctx context.Context, dir, id string, input DiskResizeInput,
	resize func(context.Context, compute.Definition, uint64) error,
) (DiskResizeResult, error) {
	if retired, err := compute.DefinitionRetired(dir, id); err != nil {
		return DiskResizeResult{}, err
	} else if retired {
		return DiskResizeResult{}, VMError{"vm_retired"}
	}
	disk, err := compute.Load(dir, id)
	if errors.Is(err, os.ErrNotExist) {
		return DiskResizeResult{}, VMError{"vm_not_found"}
	}
	if err != nil {
		return DiskResizeResult{}, err
	}
	if disk.LastDiskResizeID == input.OperationID {
		if disk.DiskGiB != input.DiskGiB {
			return DiskResizeResult{}, VMError{"vm_disk_resize_conflict"}
		}
		return DiskResizeResult{ID: id, DiskGiB: disk.DiskGiB, Revision: disk.Revision()}, compute.SyncDefinitions(dir)
	}
	if disk.Revision() != input.Revision {
		return DiskResizeResult{}, VMError{"vm_revision_changed"}
	}
	if err := ensureVMStorageMoveIdle(dir, id); err != nil {
		return DiskResizeResult{}, err
	}
	err = resize(ctx, disk, input.DiskGiB)
	switch {
	case errors.Is(err, compute.ErrDiskResizeSize):
		return DiskResizeResult{}, VMError{"vm_disk_resize_size"}
	case errors.Is(err, compute.ErrDiskResizeRunning):
		return DiskResizeResult{}, VMError{"vm_disk_resize_running"}
	case errors.Is(err, compute.ErrDiskResizeUnsupported):
		return DiskResizeResult{}, VMError{"vm_disk_resize_unsupported"}
	case errors.Is(err, compute.ErrVMOwnership):
		return DiskResizeResult{}, VMError{"vm_ownership_unconfirmed"}
	case disk.StoragePolicy.Valid() && (errors.Is(err, storage.ErrVMVolumeCapacity) ||
		errors.Is(err, storage.ErrVMStoragePolicyMismatch) || errors.Is(err, storage.ErrZFSChangeBlocked)):
		return DiskResizeResult{}, vmStorageError(err)
	case err != nil:
		return DiskResizeResult{}, VMError{"vm_disk_resize_unknown"}
	}
	disk.DiskGiB, disk.LastDiskResizeID = input.DiskGiB, input.OperationID
	if err := compute.CommitEdit(dir, disk); err != nil {
		return DiskResizeResult{}, VMError{"vm_disk_resize_unknown"}
	}
	return DiskResizeResult{ID: id, DiskGiB: disk.DiskGiB, Revision: disk.Revision()}, nil
}

func (c *Client) ResizeVMDisk(ctx context.Context, agentID, id string, input DiskResizeInput) (DiskResizeResult, error) {
	if !ValidID(agentID) || !ValidID(id) || !input.Valid() {
		return DiskResizeResult{}, VMError{"invalid_vm_disk_resize"}
	}
	var result DiskResizeResult
	err := c.jsonOperation(ctx, agentID, "/v1/vms/"+id+"/disk-resize", input, &result)
	if err == nil && (result.ID != id || result.DiskGiB != input.DiskGiB || !compute.ValidMediaDigest(result.Revision)) {
		return DiskResizeResult{}, ErrProtocol
	}
	return result, err
}
