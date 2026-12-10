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
	Revision   string `json:"revision"`
	DiskGiB    uint64 `json:"diskGiB"`
	DataDiskID string `json:"dataDiskId,omitempty"`
}

func (input DiskResize) Valid() bool {
	return compute.ValidMediaDigest(input.Revision) && compute.ValidDiskGiB(input.DiskGiB) &&
		(input.DataDiskID == "" || ValidID(input.DataDiskID))
}

type DiskResizeInput struct {
	OperationID string `json:"operationId"`
	DiskResize
}

func (input DiskResizeInput) Valid() bool {
	return ValidID(input.OperationID) && input.DiskResize.Valid()
}

type DiskResizeResult struct {
	ID         string `json:"id"`
	Revision   string `json:"revision"`
	DiskGiB    uint64 `json:"diskGiB"`
	DataDiskID string `json:"dataDiskId,omitempty"`
}

func (l Linux) ResizeVMDisk(ctx context.Context, id string, input DiskResizeInput) (DiskResizeResult, error) {
	if !ValidID(id) || !input.Valid() || input.DataDiskID == id {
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
	if input.DataDiskID != "" {
		return resizeDataDiskDefinition(ctx, dir, disk, input)
	}
	for _, dataDisk := range disk.DataDisks {
		if dataDisk.LastResizeID == input.OperationID {
			return DiskResizeResult{}, VMError{"vm_disk_resize_conflict"}
		}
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
	case errors.Is(err, compute.ErrDiskResizeExternalBitmap):
		return DiskResizeResult{}, VMError{"vm_disk_resize_external_bitmap"}
	case errors.Is(err, compute.ErrDiskResizeUnsupported):
		return DiskResizeResult{}, VMError{"vm_disk_resize_unsupported"}
	case errors.Is(err, compute.ErrMountedSystemDisk):
		return DiskResizeResult{}, VMError{"vm_system_datastore_unavailable"}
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

func resizeDataDiskDefinition(ctx context.Context, dir string, vm compute.Definition, input DiskResizeInput) (DiskResizeResult, error) {
	result, err := compute.ResizeVMDataDisk(ctx, dir, vm, compute.VMDataDiskResize{
		OperationID: input.OperationID, Revision: input.Revision, DiskID: input.DataDiskID, SizeGiB: input.DiskGiB,
	})
	switch {
	case errors.Is(err, compute.ErrDiskResizeExternalBitmap):
		if errors.Is(err, compute.ErrDiskResizeUnverified) {
			return DiskResizeResult{}, VMError{"vm_disk_resize_external_bitmap_pending"}
		}
		return DiskResizeResult{}, VMError{"vm_disk_resize_external_bitmap"}
	case errors.Is(err, compute.ErrDiskResizeUnverified):
		return DiskResizeResult{}, VMError{"vm_disk_resize_unknown"}
	case errors.Is(err, compute.ErrDataDiskResizeConflict):
		return DiskResizeResult{}, VMError{"vm_data_disk_resize_conflict"}
	case errors.Is(err, compute.ErrDiskResizeSize):
		return DiskResizeResult{}, VMError{"vm_data_disk_resize_size"}
	case errors.Is(err, compute.ErrDataDiskResizeState):
		return DiskResizeResult{}, VMError{"vm_data_disk_resize_state"}
	case errors.Is(err, compute.ErrDiskResizeUnsupported):
		return DiskResizeResult{}, VMError{"vm_data_disk_resize_unsupported"}
	case errors.Is(err, compute.ErrVMDataDiskUnavailable):
		return DiskResizeResult{}, VMError{"vm_data_disk_file_unavailable"}
	case errors.Is(err, compute.ErrDataDiskResizeInProgress):
		return DiskResizeResult{}, VMError{"vm_data_disk_resize_in_progress"}
	case errors.Is(err, compute.ErrVMBackupReplacementInProgress):
		return DiskResizeResult{}, VMError{"backup_restore_replacement_in_progress"}
	case errors.Is(err, compute.ErrVMStorageMoveInProgress):
		return DiskResizeResult{}, VMError{"vm_storage_move_in_progress"}
	case err != nil:
		return DiskResizeResult{}, VMError{"vm_disk_resize_unknown"}
	}
	return DiskResizeResult{ID: result.ID, Revision: result.Revision(), DiskGiB: input.DiskGiB, DataDiskID: input.DataDiskID}, nil
}

func (c *Client) ResizeVMDisk(ctx context.Context, agentID, id string, input DiskResizeInput) (DiskResizeResult, error) {
	if !ValidID(agentID) || !ValidID(id) || !input.Valid() || input.DataDiskID == id {
		return DiskResizeResult{}, VMError{"invalid_vm_disk_resize"}
	}
	var result DiskResizeResult
	err := c.jsonOperation(ctx, agentID, "/v1/vms/"+id+"/disk-resize", input, &result)
	if err == nil && (result.ID != id || result.DiskGiB != input.DiskGiB || result.DataDiskID != input.DataDiskID || !compute.ValidMediaDigest(result.Revision)) {
		return DiskResizeResult{}, ErrProtocol
	}
	return result, err
}
