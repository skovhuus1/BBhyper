//go:build linux

package compute

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
)

// ReconstructVM copies a selected recovery disk and registers a stopped VM.
// Hardware settings come from the operator, and the recovered VM starts disconnected.
func ReconstructVM(ctx context.Context, vm Definition, source RecoverySystemDisk) (Definition, error) {
	return reconstructVM(ctx, vm, source, DefinitionsDir, "/var/lib", "/run")
}

func reconstructVM(ctx context.Context, vm Definition, source RecoverySystemDisk, definitions, state, runtime string) (Definition, error) {
	vm.Name = strings.TrimSpace(vm.Name)
	if vm.GuestFirmware.Mode == FirmwareBIOS {
		vm.GuestFirmware.Mode = ""
	}
	vm.DiskGiB = 1 // Staging records the verified size of the new copy.
	if !source.Valid() || vm.ID == source.VMID || vm.Clustered() || vm.HasConnectedNetworkAdapters() ||
		vm.AttachedISO() != (ISOAttachment{}) || vm.ZFSVolume != (storage.VMVolumeRef{}) ||
		vm.ImportedDisk != (ImportedDisk{}) || vm.DataDiskController || vm.UbuntuAutoinstall {
		return Definition{}, errors.New("provide a recovery source and a different, disconnected VM definition")
	}
	if err := vm.Validate(); err != nil {
		return Definition{}, err
	}
	request, err := json.Marshal(struct {
		VM       Definition
		Recovery RecoverySystemDisk
	}{vm, source})
	if err != nil {
		return Definition{}, err
	}
	receipt := fmt.Sprintf("%x", sha256.Sum256(request))
	return provisionVMWithDisk(ctx, vm, receipt, definitions, state, network.GroupsDir, func(stage string) (DiskConversion, error) {
		disk, size, err := openRecoverableSystemDisk(ctx, source, definitions, state, runtime)
		if err != nil {
			return DiskConversion{}, err
		}
		defer disk.file.Close()
		if err := prepareGuestFirmware(stage, vm.GuestFirmware); err != nil {
			return DiskConversion{}, err
		}
		return convertRecoveredDisk(ctx, disk, size, filepath.Join(stage, "disk.qcow2"))
	})
}

// A stopped DynamicUser guest can leave a private image owned by its old UID.
// Use a read-only NBD view opened by that owner. The conversion sandbox can
// then write its root-owned output without changing permissions on the source.
func convertRecoveredDisk(ctx context.Context, disk openDiskImport, size uint64, target string) (DiskConversion, error) {
	if disk.driver != "qcow2" || disk.info.Uid == uint32(os.Geteuid()) {
		return convertOpenDisk(ctx, disk, size, target)
	}
	image, err := inspectBackupQCOW2(ctx, disk)
	if err != nil {
		return DiskConversion{}, fmt.Errorf("%w: %w", ErrImportFormat, err)
	}
	if image.VirtualSize != size {
		return DiskConversion{}, ErrImportChanged
	}
	view, err := openBackupDiskView(ctx, disk, "")
	if err != nil {
		return DiskConversion{}, err
	}
	defer view.Close()
	disk.driver = "raw"
	disk.argument = "nbd+unix:///?socket=" + diskToolSocketDirectory + "/" + backupViewSocket
	disk.extent = disk.argument
	disk.size = int64(size)
	disk.managedSnapshots = false
	disk.sandbox = diskToolSandbox{socketDirectory: view.work}
	return convertOpenDisk(ctx, disk, size, target)
}

func openRecoverableSystemDisk(ctx context.Context, input RecoverySystemDisk, definitions, state, runtime string) (openDiskImport, uint64, error) {
	var disk openDiskImport
	var size uint64
	err := WithDefinitionLock(ctx, definitions, false, func() error {
		var volumes []storage.RecoveryVMVolume
		if input.ZFSVolume.Valid() {
			var status string
			volumes, status = storage.ObserveVMRecoveryVolumes(ctx)
			if status != "available" {
				return ErrRecoveryDiskInventoryUnavailable
			}
		}
		candidates, err := collectRecoveryDisks(ctx, definitions, state, runtime, volumes)
		if err != nil {
			return err
		}
		index := slices.IndexFunc(candidates, func(row RecoveryDisk) bool {
			return row.VMID == input.VMID && row.DiskID == "" && row.ZFSVolume == input.ZFSVolume
		})
		if index < 0 {
			return ErrRecoverySourceMissing
		}
		candidate := candidates[index]
		if candidate.Review && (!input.ConfirmMigrationRecord || !candidate.ZFSReadOnly) {
			return ErrRecoverySourceReview
		}
		if input.ExpectedRevision != "" && (candidate.Revision != input.ExpectedRevision || candidate.SizeBytes != input.ExpectedBytes) {
			return ErrImportChanged
		}
		size = candidate.SizeBytes
		disk, err = openRecoveryCandidate(ctx, candidate, state)
		return err
	})
	if err != nil {
		return openDiskImport{}, 0, err
	}
	checkIdentity := disk.checkBeforePublish
	disk.checkBeforePublish = func() error {
		return WithDefinitionLock(ctx, definitions, false, func() error {
			inUse, err := recoveryGuestInUse(definitions, runtime, input.VMID)
			if err != nil {
				return err
			}
			if inUse {
				return ErrImportChanged
			}
			return checkIdentity()
		})
	}
	return disk, size, nil
}

func openRecoveryCandidate(ctx context.Context, candidate RecoveryDisk, state string) (openDiskImport, error) {
	if candidate.ZFSVolume.Valid() {
		if candidate.SizeBytes == 0 || candidate.SizeBytes > math.MaxInt64 {
			return openDiskImport{}, ErrImportFormat
		}
		disk, err := openColdZFSSystemDisk(ctx, candidate.VMID, candidate.ZFSVolume, candidate.SizeBytes)
		if err != nil {
			return openDiskImport{}, err
		}
		disk.checkBeforePublish = func() error {
			volume, err := storage.ReadVMVolume(ctx, candidate.VMID, candidate.ZFSVolume)
			if err != nil || volume.Dataset != candidate.Name || volume.SizeBytes != candidate.SizeBytes {
				return ErrImportChanged
			}
			return storage.CheckVMVolumeReadHandle(disk.file, candidate.SizeBytes)
		}
		return disk, nil
	}
	layout, err := InspectVMState(state, candidate.VMID)
	if err != nil {
		return openDiskImport{}, err
	}
	if !layout.Disk {
		return openDiskImport{}, ErrRecoverySourceMissing
	}
	file, info, err := openImportDisk(layout.diskPath)
	if err != nil {
		return openDiskImport{}, err
	}
	if importDiskRevision(info) != candidate.Revision {
		_ = file.Close()
		return openDiskImport{}, ErrImportChanged
	}
	disk := diskConverterInput(file, info)
	disk.managedSnapshots = true
	disk.checkBeforePublish = func() error {
		var current unix.Stat_t
		if err := unix.Lstat(layout.diskPath, &current); err != nil || importDiskRevision(current) != importDiskRevision(info) {
			return ErrImportChanged
		}
		return nil
	}
	return disk, nil
}
