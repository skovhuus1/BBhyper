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
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/network-engine"
)

func ImportLocalVM(ctx context.Context, vm Definition, source, format string) (Definition, error) {
	if os.Geteuid() != 0 {
		return Definition{}, errors.New("import a VM from the root console on the destination host")
	}
	if vm.ModernCPU && !VMModernCPUAvailable() {
		return Definition{}, ErrModernCPUUnavailable
	}
	if vm.NetworkVLAN != 0 {
		group, err := network.Group(network.GroupsDir, vm.NetworkVLAN)
		if err != nil {
			return Definition{}, err
		}
		vm.NetworkGeneration = group.Generation
	}
	return importLocalVM(ctx, vm, source, format, DefinitionsDir, "/var/lib", network.GroupsDir)
}

func importLocalVM(ctx context.Context, vm Definition, source, format, definitions, state, groups string) (Definition, error) {
	return importVMFromDisk(ctx, vm, diskImportOrigin{Path: source, Format: format}, definitions, state, groups)
}

func importVMFromDisk(ctx context.Context, vm Definition, source diskImportOrigin, definitions, state, groups string) (Definition, error) {
	vm.Name = strings.TrimSpace(vm.Name)
	if vm.GuestFirmware.Mode == FirmwareBIOS {
		vm.GuestFirmware.Mode = ""
	}
	vm.DiskGiB = 1 // The final size is set after inspecting the converted image.
	if !filepath.IsAbs(source.Path) || vm.AttachedISO() != (ISOAttachment{}) ||
		vm.ImportedDisk != (ImportedDisk{}) || vm.UbuntuAutoinstall {
		return Definition{}, errors.New("provide a standalone disk and a new VM definition")
	}
	if err := vm.Validate(); err != nil {
		return Definition{}, err
	}
	if !validImportSourceFormat(source.Format) {
		return Definition{}, ErrImportFormat
	}
	source.Path = filepath.Clean(source.Path)
	if (source.Format == "ova" || source.Format == "ovf") && source.Revision == "" {
		archive, err := openOVFExport(ctx, source, false)
		if err != nil {
			return Definition{}, err
		}
		source.OVFModel = archive.plan.Suggested.PrimaryNICModel
		source.OVFAdapters = archive.plan.Suggested.AdditionalNetworkAdapters
		archive.close()
		if vm.NICModel == "" {
			vm.NICModel = source.OVFModel
		}
		adapters, err := source.OVFAdapters.configuration("")
		if err != nil {
			return Definition{}, err
		}
		vm.SetAdditionalNetworkAdapters(adapters)
	}
	for _, adapter := range vm.NetworkAdapters() {
		if adapter.Model.Effective() != NICVirtIO && !adapter.Model.Supported(ctx) {
			return Definition{}, ErrVMNICModelUnavailable
		}
	}
	var encoded []byte
	var err error
	if source.Revision == "" {
		// Keep the receipt identity used by previous local console imports.
		encoded, err = json.Marshal(struct {
			VM             Definition
			Source, Format string
		}{vm, source.Path, source.Format})
	} else {
		encoded, err = json.Marshal(struct {
			VM     Definition
			Source diskImportOrigin
		}{vm, source})
	}
	if err != nil {
		return Definition{}, err
	}
	request := fmt.Sprintf("%x", sha256.Sum256(encoded))
	if source.Format == "ova" || source.Format == "ovf" {
		return provisionVMState(ctx, vm, request, definitions, state, groups, "", func(stage string) (Definition, error) {
			return stageVMState(stage, func() (Definition, error) {
				if err := prepareGuestFirmware(stage, vm.GuestFirmware); err != nil {
					return Definition{}, err
				}
				return stageOVF(ctx, source, vm, request, stage)
			})
		})
	}
	return provisionImportedVM(ctx, vm, request, definitions, state, groups, func(target string) (DiskConversion, error) {
		switch source.Format {
		case "xva":
			return convertXVA(ctx, source, target)

		default:
			return convertDisk(ctx, source, target)
		}
	})
}

func provisionImportedVM(ctx context.Context, vm Definition, request, definitions, state, groups string, convert func(string) (DiskConversion, error)) (Definition, error) {
	if vm.SystemDiskStorageID == "" {
		return provisionVMWithDisk(ctx, vm, request, definitions, state, groups, func(stage string) (DiskConversion, error) {
			if err := prepareGuestFirmware(stage, vm.GuestFirmware); err != nil {
				return DiskConversion{}, err
			}
			return convert(filepath.Join(stage, "disk.qcow2"))
		})
	}
	return provisionVMState(ctx, vm, request, definitions, state, groups, "", func(stage string) (Definition, error) {
		return stageVMState(stage, func() (Definition, error) {
			if err := prepareGuestFirmware(stage, vm.GuestFirmware); err != nil {
				return Definition{}, err
			}
			return stageMountedImport(ctx, vm, request, stage, convert)
		})
	})
}

func provisionVMWithDisk(ctx context.Context, vm Definition, request, definitions, state, groups string, build func(string) (DiskConversion, error)) (Definition, error) {
	return provisionVMState(ctx, vm, request, definitions, state, groups, "", func(stage string) (Definition, error) {
		return stageImportedDisk(vm, request, stage, build)
	})
}

func provisionVMState(ctx context.Context, vm Definition, request, definitions, state, groups, pool string, build func(string) (Definition, error)) (Definition, error) {
	private := filepath.Join(state, "private")
	if err := os.Mkdir(private, 0700); err == nil {
		if err := SyncDefinitions(state); err != nil {
			return Definition{}, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return Definition{}, err
	}
	if err := requirePrivateVMStateRoot(private); err != nil {
		return Definition{}, err
	}
	var result Definition
	err := WithDefinitionLock(ctx, private, true, func() (err error) {
		stage := filepath.Join(private, ".bbhyper-import-"+vm.ID)
		guest := filepath.Join(private, "bbhyper-guest-"+vm.ID)
		if err := WithDefinitionLock(ctx, definitions, true, func() error {
			var err error
			result, err = existingVMProvision(ctx, definitions, state, vm.ID, request, pool)
			return err
		}); err != nil {
			return err
		}
		if result.ID != "" {
			return verifyMountedVMDataDisks(ctx, result)
		}
		layout, err := InspectVMState(state, vm.ID)
		if err != nil {
			return err
		}
		prepared := guest
		publishedState := false
		if !layout.Directory {
			prepared = stage
			staged, stageErr := build(stage)
			if stageErr != nil {
				return stageErr
			}
			defer os.RemoveAll(stage)
			defer func() {
				if publishedState || result.ID != "" {
					return
				}
				if staged.ZFSVolume.Valid() {
					err = errors.Join(err, discardRestoreVolume(ctx, staged))
				}
				if staged.SystemDiskStorageID != "" && staged.ImportedDisk.Request == request {
					cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
					err = errors.Join(err, RemoveMountedSystemDisk(cleanup, staged))
					cancel()
				}
				if staged.HasMountedDataDisks() {
					err = errors.Join(err, discardUnpublishedMountedData(ctx, staged, request))
				}
			}()
		}
		publish := func() error {
			return WithDefinitionLock(ctx, definitions, true, func() error {
				current, err := existingVMProvision(ctx, definitions, state, vm.ID, request, pool)
				if err != nil {
					return err
				}
				if current.ID != "" {
					result = current
					return verifyMountedVMDataDisks(ctx, current)
				}
				machine, err := readVMProvisionReceipt(ctx, prepared, vm.ID, request, pool)
				if err != nil {
					return err
				}
				if err := verifyMountedVMDataDisks(ctx, machine); err != nil {
					return err
				}
				if prepared == stage {
					currentState, err := InspectVMState(state, vm.ID)
					if err != nil {
						return err
					}
					if currentState.Directory {
						return ErrVMStateLayout
					}
					if err := unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, guest, unix.RENAME_NOREPLACE); err != nil {
						return err
					}
					publishedState = true
				}
				if err := SyncDefinitions(private); err != nil {
					return err
				}
				if err := Save(definitions, machine); err != nil {
					return err
				}
				result = machine
				return nil
			})
		}
		if !vm.HasConnectedNetworkAdapters() {
			return publish()
		}
		return network.WithGroupLock(ctx, groups, func() error {
			if err := vm.CheckNetworkGroups(groups); err != nil {
				return err
			}
			return publish()
		})
	})
	return result, err
}

func existingVMProvision(ctx context.Context, definitions, state, id, request, pool string) (Definition, error) {
	if pool == "" {
		return existingDiskImport(ctx, definitions, state, id, request)
	}
	retired, err := DefinitionRetired(definitions, id)
	if err != nil {
		return Definition{}, err
	}
	if retired {
		return Definition{}, ErrVMRetired
	}
	existing, err := Load(definitions, id)
	if errors.Is(err, os.ErrNotExist) {
		return Definition{}, nil
	}
	if err != nil {
		return Definition{}, err
	}
	original, err := readVMProvisionReceipt(ctx, filepath.Join(state, "private", "bbhyper-guest-"+id), id, request, pool)
	if err != nil || original.ZFSVolume != existing.ZFSVolume {
		return Definition{}, errors.Join(ErrImportConflict, err)
	}
	return existing, SyncDefinitions(definitions)
}

func existingDiskImport(ctx context.Context, definitions, state, id, request string) (Definition, error) {
	retired, err := DefinitionRetired(definitions, id)
	if err != nil {
		return Definition{}, err
	}
	if retired {
		return Definition{}, ErrVMRetired
	}
	existing, err := Load(definitions, id)
	if errors.Is(err, os.ErrNotExist) {
		return Definition{}, nil
	}
	if err != nil {
		return Definition{}, err
	}
	if existing.ImportedDisk.Request != request {
		return Definition{}, ErrImportConflict
	}
	layout, err := InspectVMDisks(ctx, state, existing)
	if err != nil {
		return Definition{}, err
	}
	if !layout.Disk || !layout.Directory {
		return Definition{}, errors.New("the imported system disk or import state is missing")
	}
	if err := validateImportedDisk(layout.directoryPath, existing); err != nil {
		return Definition{}, err
	}
	return existing, SyncDefinitions(definitions)
}

func stageImportedDisk(vm Definition, request, stage string, build func(string) (DiskConversion, error)) (Definition, error) {
	return stageVMState(stage, func() (Definition, error) {
		disk, err := build(stage)
		if err != nil {
			return Definition{}, err
		}
		return recordImportedDisk(vm, request, stage, disk)
	})
}

func stageVMState(stage string, build func() (Definition, error)) (_ Definition, err error) {
	if err := requirePrivateVMStateRoot(stage); err == nil {
		// The import lock excludes any live writer of this operation's staging directory.
		if err := os.RemoveAll(stage); err != nil {
			return Definition{}, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Definition{}, err
	}
	if err := os.Mkdir(stage, 0700); err != nil {
		return Definition{}, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(stage)
		}
	}()
	return build()
}

func recordImportedDisk(vm Definition, request, stage string, disk DiskConversion) (Definition, error) {
	vm = withImportedDisk(vm, request, disk)
	if err := vm.Validate(); err != nil {
		return Definition{}, err
	}
	file, err := os.OpenFile(filepath.Join(stage, importReceipt), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return Definition{}, err
	}
	defer file.Close()
	if err := json.NewEncoder(file).Encode(vm); err != nil {
		return Definition{}, err
	}
	if err := file.Sync(); err != nil {
		return Definition{}, err
	}
	return vm, SyncDefinitions(stage)
}

func withImportedDisk(vm Definition, request string, disk DiskConversion) Definition {
	vm.ImportedDisk = ImportedDisk{Request: request, SourceFormat: disk.SourceFormat, VirtualBytes: disk.VirtualBytes, PackageFormat: disk.PackageFormat}
	vm.DiskGiB = vm.ImportedDisk.sizeGiB()
	return vm
}

func requirePrivateVMStateRoot(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return ErrVMStateLayout
	}
	return nil
}
