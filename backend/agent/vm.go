package agent

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"

	"virtualization-platform/backend/media"
	"virtualization-platform/compute-engine"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
)

type VMRequest struct {
	Name                    string                 `json:"name"`
	VCPUs                   uint                   `json:"vcpus"`
	MemoryMiB               uint64                 `json:"memoryMiB"`
	DiskGiB                 uint64                 `json:"diskGiB"`
	DiskBus                 string                 `json:"diskBus,omitempty"`
	SystemDiskStorageID     string                 `json:"systemDiskStorageId,omitempty"`
	ZFSPoolGUID             string                 `json:"zfsPoolGuid,omitempty"`
	StoragePolicyID         string                 `json:"storagePolicyId,omitempty"`
	StoragePolicyRevision   int64                  `json:"storagePolicyRevision,omitempty"`
	StoragePlacement        *VMStoragePlacement    `json:"storagePlacement,omitempty"`
	ISO                     string                 `json:"iso,omitempty"`
	ISOStorageID            string                 `json:"isoStorageId,omitempty"`
	ExternalISO             compute.ExternalISO    `json:"externalISO,omitzero"`
	ISOSHA256               string                 `json:"isoSha256,omitempty"`
	ISOTemporary            bool                   `json:"isoTemporary,omitempty"`
	ISOCacheID              string                 `json:"isoCacheId,omitempty"`
	Start                   bool                   `json:"start"`
	UbuntuProfile           *compute.UbuntuProfile `json:"ubuntuProfile,omitempty"`
	NetworkVLAN             uint16                 `json:"networkVlan,omitempty"`
	NetworkGeneration       string                 `json:"networkGeneration,omitempty"`
	GuestFirmware           compute.GuestFirmware  `json:"guestFirmware,omitzero"`
	GuestAgentEnabled       bool                   `json:"guestAgentEnabled,omitempty"`
	NestedVirtualization    bool                   `json:"nestedVirtualization,omitempty"`
	ModernCPU               bool                   `json:"modernCPU,omitempty"`
	MemoryBalloonMinimumMiB uint64                 `json:"memoryBalloonMinimumMiB,omitempty"`
}

type VMStoragePlacement struct {
	Policy   compute.StoragePolicyAssignment `json:"policy"`
	PoolGUID string                          `json:"poolGuid"`
}

func (request VMRequest) Valid(id string) bool {
	return (request.ZFSPoolGUID == "" || storage.ValidZFSGUID(request.ZFSPoolGUID)) &&
		(request.SystemDiskStorageID == "" || request.ZFSPoolGUID == "" && request.StoragePolicyID == "" && request.StoragePlacement == nil) &&
		(request.StoragePolicyID == "" || ValidID(request.StoragePolicyID)) &&
		(request.StoragePolicyRevision == 0 || request.StoragePolicyRevision > 0 && request.StoragePolicyID != "") &&
		(request.StoragePlacement == nil || request.StoragePlacement.Policy.Valid() &&
			request.StoragePlacement.Policy.ID == request.StoragePolicyID && storage.ValidZFSGUID(request.StoragePlacement.PoolGUID) &&
			(request.StoragePolicyRevision == 0 || request.StoragePlacement.Policy.Revision == request.StoragePolicyRevision) &&
			(request.ZFSPoolGUID == "" || request.StoragePlacement.PoolGUID == request.ZFSPoolGUID)) &&
		request.Definition(id).Validate() == nil
}

func (request VMRequest) Definition(id string) compute.Definition {
	if request.GuestFirmware.Mode == compute.FirmwareBIOS {
		request.GuestFirmware.Mode = ""
	}
	return compute.Definition{
		Version: compute.Version, ID: id, Name: strings.TrimSpace(request.Name),
		VCPUs: request.VCPUs, MemoryMiB: request.MemoryMiB, DiskGiB: request.DiskGiB, DiskBus: request.DiskBus,
		SystemDiskStorageID: request.SystemDiskStorageID,
		ISO:                 request.ISO, ISOStorageID: request.ISOStorageID, ExternalISO: request.ExternalISO,
		ISOSHA256: request.ISOSHA256, ISOTemporary: request.ISOTemporary, ISOCacheID: request.ISOCacheID,
		UbuntuAutoinstall: request.UbuntuProfile != nil, NetworkVLAN: request.NetworkVLAN, NetworkGeneration: request.NetworkGeneration,
		GuestFirmware:        request.GuestFirmware,
		GuestAgentEnabled:    request.GuestAgentEnabled,
		NestedVirtualization: request.NestedVirtualization,
		ModernCPU:            request.ModernCPU,
		MemoryBalloon:        compute.MemoryBalloon{MinimumMiB: request.MemoryBalloonMinimumMiB},
	}
}

type VMResult struct {
	ID    string `json:"id"`
	State string `json:"state"`
}

type VMError struct {
	Code string `json:"code"`
}

func (e VMError) Error() string { return e.Code }

func (l Linux) CreateVM(ctx context.Context, id string, request VMRequest) (VMResult, error) {
	machine := request.Definition(id)
	if !request.Valid(id) || (request.StoragePolicyID != "" && request.StoragePlacement == nil) {
		return VMResult{}, VMError{"invalid_vm"}
	}
	poolGUID := request.ZFSPoolGUID
	if request.StoragePlacement != nil {
		poolGUID = request.StoragePlacement.PoolGUID
		machine.StoragePolicy = request.StoragePlacement.Policy
	}
	if request.UbuntuProfile != nil && (!request.Start || request.UbuntuProfile.Network != nil && request.NetworkVLAN == 0) {
		return VMResult{}, VMError{"invalid_vm"}
	}
	if runtime.GOOS != "linux" {
		return VMResult{}, VMError{"compute_unavailable"}
	}
	if _, err := os.Stat(compute.QEMU); err != nil {
		return VMResult{}, VMError{"compute_unavailable"}
	}
	if poolGUID != "" && !compute.ZFSSystemDiskReady() {
		return VMResult{}, VMError{"vm_zfs_pool_unavailable"}
	}
	if machine.GuestFirmware.NeedsHostSupport() && !compute.AvailableGuestFirmware().Supports(machine.GuestFirmware) {
		return VMResult{}, VMError{"vm_firmware_unavailable"}
	}
	if machine.NestedVirtualization {
		if code := compute.VMSupportedNestedVirtualization().ErrorCode(); code != "" {
			return VMResult{}, VMError{Code: code}
		}
	}
	if machine.ModernCPU && !compute.VMModernCPUAvailable() {
		return VMResult{}, VMError{"vm_modern_cpu_unavailable"}
	}
	if machine.NetworkVLAN != 0 {
		if _, err := network.Group(network.GroupsDir, machine.NetworkVLAN); err != nil {
			return VMResult{}, VMError{"vm_network_missing"}
		}
		if !network.Available(ctx) {
			return VMResult{}, VMError{"vm_network_unavailable"}
		}
	}
	_, total := hostMemory()
	if machine.VCPUs > uint(runtime.NumCPU()) || (total != nil && machine.MemoryMiB > uint64(*total)>>20) {
		return VMResult{}, VMError{"vm_capacity"}
	}
	if request.UbuntuProfile != nil {
		device, err := os.Stat("/dev/kvm")
		if err != nil || device.Mode()&os.ModeCharDevice == 0 {
			return VMResult{}, VMError{"kvm_unavailable"}
		}
	}
	if err := ctx.Err(); err != nil {
		return VMResult{}, err
	}
	persist := func() error {
		return compute.WithDefinitionLock(ctx, compute.DefinitionsDir, true, func() error {
			if err := validateVMISO(machine); err != nil {
				return err
			}
			if request.UbuntuProfile != nil {
				if !compute.UbuntuToolReady() || !directoryWritable(compute.UbuntuCredentialsDir) {
					return VMError{"vm_autoinstall_unavailable"}
				}
				if err := compute.SaveUbuntuProfile(compute.UbuntuCredentialsDir, id, *request.UbuntuProfile); err != nil {
					return VMError{"vm_autoinstall_profile"}
				}
			}
			return persistVMWithStorage(ctx, compute.DefinitionsDir, machine, poolGUID)
		})
	}
	var err error
	if machine.NetworkVLAN != 0 {
		err = network.WithGroupLock(ctx, network.GroupsDir, func() error {
			err := network.CheckVMGroup(network.GroupsDir, machine.NetworkVLAN, machine.NetworkGeneration)
			if errors.Is(err, network.ErrGroupChanged) {
				return VMError{"port_group_plan_changed"}
			}
			if err != nil {
				return VMError{"vm_network_missing"}
			}
			return persist()
		})
	} else {
		err = persist()
	}
	if err != nil {
		return VMResult{}, err
	}
	if request.Start {
		if request.UbuntuProfile != nil {
			if err := compute.QueueUbuntuStart(ctx, id); err != nil {
				if ctx.Err() != nil {
					return VMResult{}, ctx.Err()
				}
				return VMResult{}, VMError{"vm_start_failed"}
			}
			return VMResult{ID: id, State: "starting"}, nil
		}
		if err := compute.Start(ctx, id); err != nil {
			if code := vmStartCapacityCode(err); code != "" {
				return VMResult{}, VMError{code}
			}
			if errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
				return VMResult{}, err
			}
			return VMResult{}, VMError{"vm_start_failed"}
		}
	}
	state, err := compute.State(ctx, compute.SocketPath(id))
	if err != nil {
		return VMResult{}, err
	}
	return VMResult{ID: id, State: domainState(state.State)}, nil
}

func validateVMISO(machine compute.Definition) error {
	if machine.ExternalISO.Valid() {
		file, err := compute.OpenExternalISO(machine.ExternalISO)
		if err != nil {
			return isoLibraryError(err)
		}
		return file.Close()
	}
	path, err := machine.ISOFile(compute.MediaDir)
	if errors.Is(err, storage.ErrLocalISOStore) {
		return VMError{"iso_storage_unavailable"}
	}
	if err != nil {
		return VMError{"vm_iso_missing"}
	}
	if machine.ISOCacheID != "" {
		ref := media.CacheReference{ID: machine.ISOCacheID, SHA256: machine.ISOSHA256, StorageID: machine.ISOStorageID}
		if !ref.Matches(path) {
			return VMError{"vm_iso_changed"}
		}
	}
	return nil
}

func vmStartCapacityCode(err error) string {
	var nested compute.NestedVirtualizationError
	switch {
	case errors.As(err, &nested):
		return nested.Status.ErrorCode()
	case errors.Is(err, compute.ErrDiskCapacity):
		return "vm_disk_capacity"
	case errors.Is(err, compute.ErrMountedSystemDisk):
		return "vm_system_datastore_unavailable"
	case errors.Is(err, compute.ErrVMHAReserve):
		return "vm_ha_reserve"
	case errors.Is(err, compute.ErrVMHAAdmissionUnavailable):
		return "vm_ha_admission_unavailable"
	case errors.Is(err, compute.ErrVMCPUPolicyUnavailable):
		return "vm_cpu_policy_unavailable"
	case errors.Is(err, network.ErrGuestPolicyUnavailable):
		return "vm_guest_policy_unavailable"
	case errors.Is(err, compute.ErrVMNICModelUnavailable):
		return "vm_nic_model_unavailable"
	default:
		return ""
	}
}

func persistVM(directory string, machine compute.Definition) error {
	err := compute.Save(directory, machine)
	if errors.Is(err, compute.ErrVMRetired) {
		return VMError{"vm_retired"}
	}
	if !errors.Is(err, os.ErrExist) {
		return err
	}
	existing, err := compute.Load(directory, machine.ID)
	if err != nil {
		return err
	}
	if existing != machine {
		return VMError{"vm_definition_conflict"}
	}
	return nil
}

// The caller holds the definition lock. A retry of a persisted definition never
// creates a blank disk if the original storage is missing.
func persistVMWithStorage(ctx context.Context, directory string, machine compute.Definition, poolGUID string) error {
	if poolGUID == "" && machine.SystemDiskStorageID == "" {
		return persistVM(directory, machine)
	}
	retired, err := compute.DefinitionRetired(directory, machine.ID)
	if err != nil {
		return err
	}
	if retired {
		return VMError{"vm_retired"}
	}
	existing, err := compute.Load(directory, machine.ID)
	if machine.SystemDiskStorageID != "" {
		switch {
		case err == nil:
			if machine != existing {
				return VMError{"vm_definition_conflict"}
			}
			if err := compute.VerifyMountedSystemDisk(ctx, machine); err != nil {
				return VMError{"vm_system_datastore_unavailable"}
			}
			return compute.SyncDefinitions(directory)
		case !errors.Is(err, os.ErrNotExist):
			return err
		}
		if err := compute.ProvisionMountedSystemDisk(ctx, machine); err != nil {
			if code := vmStartCapacityCode(err); code != "" {
				return VMError{code}
			}
			return err
		}
		return persistVM(directory, machine)
	}
	switch {
	case err == nil:
		machine.ZFSVolume = existing.ZFSVolume
		machine.Version = compute.ZFSVolumeVersion
		if !machine.ZFSVolume.Valid() || machine.ZFSVolume.PoolGUID != poolGUID || machine != existing {
			return VMError{"vm_definition_conflict"}
		}
		volume, err := storage.ReadVMVolume(ctx, machine.ID, machine.ZFSVolume)
		if err != nil {
			return vmStorageError(err)
		}
		if volume.SizeBytes != machine.SystemDiskBytes() || volume.ReadOnly {
			return VMError{"vm_zfs_volume_changed"}
		}
		return compute.SyncDefinitions(directory)
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	var volume storage.VMVolume
	if machine.StoragePolicy.Valid() {
		volume, err = storage.CreateVMVolumeForPolicy(ctx, machine.ID, poolGUID, machine.SystemDiskBytes(), machine.StoragePolicy.Constraints)
	} else {
		volume, err = storage.CreateVMVolume(ctx, machine.ID, poolGUID, machine.SystemDiskBytes())
	}
	if err != nil {
		return vmStorageError(err)
	}
	machine.ZFSVolume = volume.Ref
	machine.Version = compute.ZFSVolumeVersion
	device, err := storage.OpenVMVolumeDevice(ctx, machine.ID, machine.ZFSVolume, machine.SystemDiskBytes())
	if err != nil {
		return vmStorageError(err)
	}
	if err := device.Close(); err != nil {
		return err
	}
	return persistVM(directory, machine)
}

func vmStorageError(err error) error {
	switch {
	case errors.Is(err, storage.ErrVMStoragePolicyMismatch):
		return VMError{storage.VMStoragePolicyMismatch}
	case errors.Is(err, storage.ErrVMVolumeCapacity):
		return VMError{"vm_disk_capacity"}
	case errors.Is(err, storage.ErrVMVolumeNotFound), errors.Is(err, storage.ErrVMVolumeChanged):
		return VMError{"vm_zfs_volume_changed"}
	case errors.Is(err, storage.ErrZFSPoolNotFound), errors.Is(err, storage.ErrZFSUnavailable),
		errors.Is(err, storage.ErrZFSChangeBlocked):
		return VMError{"vm_zfs_pool_unavailable"}
	default:
		return err
	}
}

func listISOMedia() []string {
	entries, err := os.ReadDir(compute.MediaDir)
	if err != nil {
		return nil
	}
	var names []string
	for _, entry := range entries {
		if compute.ValidMediaName(entry.Name()) {
			info, err := entry.Info()
			if err == nil && info.Mode().IsRegular() && info.Size() > 0 {
				names = append(names, entry.Name())
			}
		}
	}
	return names
}
