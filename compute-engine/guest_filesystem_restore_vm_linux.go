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
	if os.Geteuid() != 0 {
		return Definition{}, os.ErrPermission
	}
	request.Name = strings.TrimSpace(request.Name)
	if !ValidID(request.SourceVMID) || !ValidID(request.GenerationID) || !ValidID(request.VMID) ||
		request.VMID == request.SourceVMID || !ValidMediaDigest(request.SourceRevision) || request.Name == "" {
		return Definition{}, errors.New("provide a source VM and revision, a snapshot generation, and a new VM identity")
	}
	const state = "/var/lib"
	encoded, err := json.Marshal(request)
	if err != nil {
		return Definition{}, err
	}
	identity := fmt.Sprintf("%x", sha256.Sum256(encoded))
	var vm Definition
	var existing Definition
	err = WithDefinitionLock(ctx, DefinitionsDir, false, func() error {
		var err error
		existing, err = existingDiskImport(DefinitionsDir, state, request.VMID, identity)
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
			return errFilesystemSnapshotRevision
		}
		if source.ZFSVolume.Valid() || source.GuestFirmware.TPM2 {
			return errFilesystemSnapshotUnavailable
		}
		vm = Definition{Version: Version, ID: request.VMID, Name: request.Name,
			VCPUs: source.VCPUs, MemoryMiB: source.MemoryMiB, DiskGiB: 1,
			DiskBus: source.DiskBus, DiskLimits: source.DiskLimits,
			GuestFirmware: source.GuestFirmware, GuestAgentEnabled: source.GuestAgentEnabled}
		return vm.Validate()
	})
	if err != nil || existing.ID != "" {
		return existing, err
	}
	return provisionVMWithDisk(ctx, vm, identity, DefinitionsDir, state, network.GroupsDir, func(stage string) (DiskConversion, error) {
		if err := prepareGuestFirmware(stage, vm.GuestFirmware); err != nil {
			return DiskConversion{}, err
		}
		return restoreGuestFilesystemDisk(ctx, request.SourceVMID, request.SourceRevision,
			request.GenerationID, filepath.Join(stage, "disk.qcow2"))
	})
}
