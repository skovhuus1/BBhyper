//go:build linux

package compute

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"virtualization-platform/network-engine"
)

// RestoreGuestFilesystemVM publishes a standalone VM from a confirmed disk
// generation. The destination ID is also the idempotency key.
func RestoreGuestFilesystemVM(ctx context.Context, request FilesystemSnapshotRestoreRequest) (Definition, error) {
	return restoreGuestFilesystemVM(ctx, request, nil)
}

func restoreGuestFilesystemVM(ctx context.Context, request FilesystemSnapshotRestoreRequest, report func(SnapshotRestoreProgress)) (Definition, error) {
	if os.Geteuid() != 0 {
		return Definition{}, os.ErrPermission
	}
	request.Name = strings.TrimSpace(request.Name)
	if !request.Valid() {
		return Definition{}, errors.New("provide a source VM and revision, a snapshot generation, and a new VM identity")
	}
	const state = "/var/lib"
	encoded, err := json.Marshal(request)
	if err != nil {
		return Definition{}, err
	}
	identity := fmt.Sprintf("%x", sha256.Sum256(encoded))
	if request.ReplaceOperationID != "" {
		return replaceFromSnapshot(ctx, request, identity, report)
	}
	var vm Definition
	var existing Definition
	var captured guestFilesystemState
	directory := filepath.Join(guestFilesystemJobs, request.SourceVMID)
	err = WithDefinitionLock(ctx, DefinitionsDir, false, func() error {
		var err error
		existing, err = existingDiskImport(ctx, DefinitionsDir, state, request.VMID, identity)
		if err != nil || existing.ID != "" {
			return err
		}
		layout, err := InspectVMState(state, request.VMID)
		if err != nil {
			return err
		}
		if layout.Directory {
			// Publication may have reached the disk rename before saving the definition.
			guest := filepath.Join(state, "private", "bbhyper-guest-"+request.VMID)
			vm, err = readImportedDiskReceipt(guest, request.VMID, identity)
			return err
		}
		source, err := Load(DefinitionsDir, request.SourceVMID)
		if err != nil {
			return err
		}
		if source.Revision() != request.SourceRevision {
			return errFilesystemRestoreSourceChanged
		}
		if !supportsSnapshotRestore(source) {
			return errFilesystemRestoreUnsupported
		}
		receipt, err := readFilesystemCaptureReceipt(directory, request.GenerationID)
		if err != nil {
			return errors.Join(errFilesystemRestoreGeneration, err)
		}
		captured = guestFilesystemState{Definition: source}
		if receipt.ID != "" {
			captured, err = readGuestFilesystemState(directory, source.ID, request.GenerationID)
			if err != nil || captured.SnapshotID != receipt.ID {
				return errors.Join(errFilesystemRestoreGeneration, err)
			}
		} else if source.GuestFirmware.TPM2 {
			return errFilesystemRestoreUnsupported
		}
		vm, err = snapshotRestoreDefinition(captured.Definition, request)
		return err
	})
	if err != nil || existing.ID != "" {
		return existing, err
	}
	return provisionVMWithDisk(ctx, vm, identity, DefinitionsDir, state, network.GroupsDir, func(stage string) (DiskConversion, error) {
		if err := restoreGuestFilesystemFirmware(ctx, directory, stage, captured); err != nil {
			return DiskConversion{}, err
		}
		result, err := restoreGuestFilesystemDisk(ctx, request.SourceVMID, request.SourceRevision,
			request.GenerationID, filepath.Join(stage, "disk.qcow2"), report)
		if err == nil && report != nil {
			report(SnapshotRestoreProgress{Stage: "publish"})
		}
		return result, err
	})
}

func snapshotRestoreDefinition(original Definition, request FilesystemSnapshotRestoreRequest) (Definition, error) {
	if !supportsSnapshotRestore(original) || !AvailableGuestFirmware().Supports(original.GuestFirmware) {
		return Definition{}, errFilesystemRestoreUnsupported
	}
	vm, err := restoredHardware(original, request.VMID, request.Name, VMModernCPUAvailable)
	if err != nil {
		return Definition{}, err
	}
	adapters, err := restoreAdapterNetworks(original.AdditionalNetworkAdapters, "")
	if err != nil {
		return Definition{}, err
	}
	vm.SetAdditionalNetworkAdapters(adapters)
	return vm, vm.Validate()
}
