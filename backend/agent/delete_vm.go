package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"

	"virtualization-platform/backend/media"
	"virtualization-platform/compute-engine"
)

type VMDelete struct {
	Revision   string `json:"revision"`
	Name       string `json:"name"`
	DiskPolicy string `json:"diskPolicy"`
}

func (input VMDelete) Valid() bool {
	return compute.ValidMediaDigest(input.Revision) && validLabel(input.Name, 160) &&
		(input.DiskPolicy == "keep" || input.DiskPolicy == "delete")
}

type VMDeleteInput struct {
	OperationID string `json:"operationId"`
	VMDelete
}

func (input VMDeleteInput) Valid() bool {
	return ValidID(input.OperationID) && input.VMDelete.Valid()
}

type VMDeleteResult struct {
	ID           string                `json:"id"`
	Disk         string                `json:"disk"`
	DiskPath     string                `json:"diskPath,omitempty"`
	TemporaryISO *media.CacheReference `json:"temporaryISO,omitempty"`
}

type deletedVM struct {
	Input      VMDeleteInput      `json:"request"`
	Definition compute.Definition `json:"definition"`
	HadDisk    bool               `json:"hadDisk"`
	Completed  bool               `json:"completed"`
}

func (record deletedVM) temporaryISO() *media.CacheReference {
	definition := record.Definition
	if definition.ISOTemporary && definition.ISOCacheID != "" {
		return &media.CacheReference{ID: definition.ISOCacheID, SHA256: definition.ISOSHA256}
	}
	if definition.FinishedInstallation.Temporary && definition.FinishedCacheID != "" {
		return &media.CacheReference{ID: definition.FinishedCacheID, SHA256: definition.FinishedInstallation.SHA256}
	}
	return nil
}

func (record deletedVM) result() VMDeleteResult {
	result := VMDeleteResult{ID: record.Definition.ID, Disk: "absent", TemporaryISO: record.temporaryISO()}
	if record.HadDisk {
		if record.Input.DiskPolicy == "keep" {
			result.Disk, result.DiskPath = "retained", compute.SystemDiskPath(result.ID)
		} else {
			result.Disk = "removed"
		}
	}
	return result
}

func loadDeletedVM(dir, id string) (deletedVM, error) {
	var record deletedVM
	archive := filepath.Join(dir, compute.RetiredDefinitions)
	entry, err := os.Lstat(archive)
	if err != nil {
		return record, err
	}
	if !entry.IsDir() {
		return record, compute.ErrVMStateLayout
	}
	path := filepath.Join(archive, id+".json")
	info, err := os.Lstat(path)
	if err != nil {
		return record, err
	}
	if !info.Mode().IsRegular() || info.Size() > 16384 {
		return record, compute.ErrVMStateLayout
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return record, err
	}
	if json.Unmarshal(data, &record) != nil || !record.Input.Valid() || record.Definition.Validate() != nil ||
		record.Definition.ID != id || record.Definition.Revision() != record.Input.Revision || record.Definition.Name != record.Input.Name {
		return record, compute.ErrVMStateLayout
	}
	return record, nil
}

type vmDeletionOperations struct {
	state            func(context.Context, string) (string, error)
	inspect          func(string) (compute.ManagedVMState, error)
	validateCleanup  func(context.Context, string) error
	cleanup          func(context.Context, string) error
	removeCredential func(string) error
}

func (l Linux) DeleteVM(ctx context.Context, id string, input VMDeleteInput) (VMDeleteResult, error) {
	if !ValidID(id) || !input.Valid() {
		return VMDeleteResult{}, VMError{"invalid_vm_delete"}
	}
	if runtime.GOOS != "linux" {
		return VMDeleteResult{}, VMError{"compute_unavailable"}
	}
	dir := compute.DefinitionsDir
	var result VMDeleteResult
	err := compute.WithDefinitionLock(ctx, dir, true, func() error {
		var err error
		result, err = deleteVM(ctx, dir, id, input, vmDeletionOperations{
			state: compute.PowerState, validateCleanup: compute.VMStateCleanable, cleanup: compute.CleanVMState,
			inspect:          func(id string) (compute.ManagedVMState, error) { return compute.InspectVMState("/var/lib", id) },
			removeCredential: func(id string) error { return compute.RemoveUbuntuCredential(compute.UbuntuCredentialsDir, id) },
		})
		return err
	})
	var known VMError
	if err != nil && !errors.As(err, &known) {
		slog.Error("VM deletion failed", "vm", id, "error", err)
	}
	return result, err
}

func deleteVM(ctx context.Context, dir, id string, input VMDeleteInput, ops vmDeletionOperations) (VMDeleteResult, error) {
	record, err := loadDeletedVM(dir, id)
	resuming := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return VMDeleteResult{}, VMError{"vm_delete_unknown"}
	}
	if resuming && record.Input != input {
		return VMDeleteResult{}, VMError{"vm_delete_conflict"}
	}
	if resuming && record.Completed {
		return record.result(), compute.SyncDefinitions(filepath.Join(dir, compute.RetiredDefinitions))
	}
	current, err := compute.Load(dir, id)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if !resuming {
			return VMDeleteResult{}, VMError{"vm_not_found"}
		}
	case err != nil:
		return VMDeleteResult{}, err
	default:
		if current.Revision() != input.Revision || current.Name != input.Name {
			if resuming {
				return VMDeleteResult{}, VMError{"vm_delete_unknown"}
			}
			return VMDeleteResult{}, VMError{"vm_revision_changed"}
		}
		state, err := ops.state(ctx, id)
		if err != nil {
			return VMDeleteResult{}, err
		}
		if state != "stopped" && state != "failed" {
			if resuming {
				return VMDeleteResult{}, VMError{"vm_delete_unknown"}
			}
			return VMDeleteResult{}, VMError{"vm_delete_active"}
		}
	}
	archive := filepath.Join(dir, compute.RetiredDefinitions)
	file := filepath.Join(archive, id+".json")
	if !resuming {
		state, err := ops.inspect(id)
		if errors.Is(err, compute.ErrVMStateLayout) {
			return VMDeleteResult{}, VMError{"vm_delete_storage"}
		}
		if err != nil {
			return VMDeleteResult{}, err
		}
		if input.DiskPolicy == "delete" {
			if err := ops.validateCleanup(ctx, id); errors.Is(err, compute.ErrVMStateLayout) {
				return VMDeleteResult{}, VMError{"vm_delete_storage"}
			} else if err != nil {
				return VMDeleteResult{}, err
			}
		}
		if err := os.Mkdir(archive, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return VMDeleteResult{}, err
		}
		if info, err := os.Lstat(archive); err != nil || !info.IsDir() {
			return VMDeleteResult{}, VMError{"vm_delete_storage"}
		}
		if err := compute.SyncDefinitions(dir); err != nil {
			return VMDeleteResult{}, err
		}
		record = deletedVM{Input: input, Definition: current, HadDisk: state.Disk}
		if err := saveOperationRecord(file, record); err != nil {
			return VMDeleteResult{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return VMDeleteResult{}, err
	}
	if err := os.Remove(filepath.Join(dir, id+".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return VMDeleteResult{}, err
	}
	if err := compute.SyncDefinitions(dir); err != nil {
		return VMDeleteResult{}, err
	}
	if input.DiskPolicy == "delete" {
		if err := ops.cleanup(ctx, id); err != nil {
			return VMDeleteResult{}, err
		}
	} else if state, err := ops.inspect(id); err != nil || state.Disk != record.HadDisk {
		return VMDeleteResult{}, VMError{"vm_delete_unknown"}
	}
	if record.Definition.UbuntuAutoinstall {
		if err := ops.removeCredential(id); err != nil {
			return VMDeleteResult{}, err
		}
	}
	record.Completed = true
	if err := saveOperationRecord(file, record); err != nil {
		return VMDeleteResult{}, err
	}
	return record.result(), nil
}

func (c *Client) DeleteVM(ctx context.Context, agentID, id string, input VMDeleteInput) (VMDeleteResult, error) {
	if !ValidID(agentID) || !ValidID(id) || !input.Valid() {
		return VMDeleteResult{}, VMError{"invalid_vm_delete"}
	}
	var result VMDeleteResult
	if err := c.jsonOperation(ctx, agentID, "/v1/vms/"+id+"/deletion", input, &result); err != nil {
		return VMDeleteResult{}, err
	}
	if result.ID != id || (result.TemporaryISO != nil && !result.TemporaryISO.Valid()) {
		return VMDeleteResult{}, ErrProtocol
	}
	switch {
	case result.Disk == "absent" && result.DiskPath == "":
	case input.DiskPolicy == "delete" && result.Disk == "removed" && result.DiskPath == "":
	case input.DiskPolicy == "keep" && result.Disk == "retained" && result.DiskPath == compute.SystemDiskPath(id):
	default:
		return VMDeleteResult{}, ErrProtocol
	}
	return result, nil
}
