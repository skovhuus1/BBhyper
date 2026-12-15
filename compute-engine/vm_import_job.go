package compute

import (
	"errors"
	"math"
	"path"
	"strings"

	"virtualization-platform/network-engine"
)

const (
	DiskImportInbox    = "/var/lib/bbhyper/content/disk-import"
	importJobUnit      = "bbhyper-vm-import@"
	VMImportChunkBytes = 8 << 20
)

var (
	ErrImportUnavailable = errors.New("VM import is unavailable on the destination")
	ErrImportChanged     = errors.New("the selected disk revision has changed")
	ErrImportSource      = errors.New("the disk source is unavailable")
	ErrImportFormat      = errors.New("the disk source does not have a supported standalone format")
	ErrImportConflict    = errors.New("the import identifier is already in use")
	ErrImportPackage     = errors.New("the export package is invalid or unsupported")
	ErrImportChecksum    = errors.New("an export file does not match the manifest")
	ErrImportTransfer    = errors.New("the VM export archive needs to be transferred")
)

type DiskImportSource struct {
	Name         string               `json:"name"`
	Revision     string               `json:"revision"`
	VirtualBytes uint64               `json:"virtualBytes"`
	Suggested    DiskImportSuggestion `json:"suggested,omitzero"`
	Export       VMImportExport       `json:"export,omitzero"`
	Recovery     RecoverySystemDisk   `json:"recovery,omitzero"`
}

type VMImportExport struct {
	ID       string           `json:"id"`
	Artifact VMExportArtifact `json:"artifact"`
	HostID   string           `json:"hostId,omitempty"`
}

func (source VMImportExport) Valid() bool {
	return ValidID(source.ID) && source.Artifact.Valid() && (source.HostID == "" || ValidID(source.HostID))
}

func ValidVMImportOffset(offset, size int64) bool {
	return offset >= 0 && offset <= size && (offset == size || offset%VMImportChunkBytes == 0)
}

func (source VMImportExport) MatchesName(name string) bool {
	if source == (VMImportExport{}) {
		return DiskImportSourceFormat(name) != ""
	}
	return source.Valid() && name == source.ID+".ova"
}

type DiskImportSuggestion struct {
	DataDiskCount             uint8              `json:"dataDiskCount,omitempty"`
	DataDiskGiB               uint64             `json:"dataDiskGiB,omitempty"`
	Name                      string             `json:"name,omitempty"`
	VCPUs                     uint               `json:"vcpus,omitempty"`
	MemoryMiB                 uint64             `json:"memoryMiB,omitempty"`
	GuestFirmware             GuestFirmware      `json:"guestFirmware,omitzero"`
	SourceNetwork             string             `json:"sourceNetwork,omitempty"`
	PrimaryNICModel           VMNICModel         `json:"primaryNicModel,omitempty"`
	AdditionalNetworkAdapters OVFNetworkAdapters `json:"additionalNetworkAdapters,omitempty"`
	DiskBus                   string             `json:"diskBus,omitempty"`
	ModernCPU                 bool               `json:"modernCPU,omitempty"`
	Manifest                  bool               `json:"manifest,omitempty"`
}

func (input DiskImportSuggestion) valid() bool {
	return input.DataDiskCount <= MaxVMDataDiskSlots && (input.DataDiskCount == 0) == (input.DataDiskGiB == 0) && isoText(input.Name, 160) && isoText(input.SourceNetwork, 255) &&
		input.PrimaryNICModel.Valid() && input.AdditionalNetworkAdapters.Valid() &&
		input.MemoryMiB <= math.MaxInt64>>20 && input.GuestFirmware.Valid() &&
		(input.DiskBus == "" || input.DiskBus == DiskBusSATA || input.DiskBus == DiskBusVirtIO)
}

type DiskImportPreview struct {
	Source    *DiskImportSource `json:"source,omitempty"`
	ErrorCode string            `json:"errorCode,omitempty"`
}

func DiskImportSourceFormat(name string) string {
	if !validISOComponent(name) || strings.TrimSpace(name) != name {
		return ""
	}
	lowerName := strings.ToLower(name)
	if strings.HasSuffix(lowerName, ".xva.gz") || strings.HasSuffix(lowerName, ".xva.zst") {
		return "xva"
	}
	format := strings.TrimPrefix(path.Ext(lowerName), ".")
	if !validImportSourceFormat(format) {
		return ""
	}
	return format
}

func (disk DiskImportSource) Valid() bool {
	format := DiskImportSourceFormat(disk.Name)
	image := ImportedDisk{VirtualBytes: disk.VirtualBytes}
	if disk.Recovery != (RecoverySystemDisk{}) {
		name := "disk.qcow2"
		if disk.Recovery.ZFSVolume.Valid() {
			name = "disk.raw"
		}
		return disk.Recovery.Valid() && disk.Recovery.ExpectedRevision == "" && disk.Recovery.ExpectedBytes == 0 &&
			disk.Name == name && ValidMediaDigest(disk.Revision) && image.validBytes() &&
			disk.Export == (VMImportExport{}) && disk.Suggested == (DiskImportSuggestion{})
	}
	return disk.Export.MatchesName(disk.Name) && ValidMediaDigest(disk.Revision) && image.validBytes() && disk.Suggested.valid() &&
		((format == "ova" || format == "ovf") ||
			(disk.Suggested.PrimaryNICModel == "" && disk.Suggested.AdditionalNetworkAdapters == "" && !disk.Suggested.ModernCPU)) &&
		(packagedImport(format) || disk.Suggested == (DiskImportSuggestion{}))
}

func (disk DiskImportSource) Packaged() bool {
	return packagedImport(DiskImportSourceFormat(disk.Name))
}

type VMImportSpec struct {
	CloudInit           CloudInit                 `json:"cloudInit,omitzero"`
	Name                string                    `json:"name"`
	VCPUs               uint                      `json:"vcpus"`
	MemoryMiB           uint64                    `json:"memoryMiB"`
	DiskBus             string                    `json:"diskBus"`
	SystemDiskStorageID string                    `json:"systemDiskStorageId,omitempty"`
	ModernCPU           bool                      `json:"modernCPU,omitempty"`
	GuestFirmware       GuestFirmware             `json:"guestFirmware,omitzero"`
	NetworkVLAN         uint16                    `json:"networkVlan,omitempty"`
	NetworkGeneration   string                    `json:"networkGeneration,omitempty"`
	AdditionalNetworks  network.VMNetworkMappings `json:"additionalNetworks,omitempty"`
	Source              DiskImportSource          `json:"source"`
}

func (spec VMImportSpec) Definition(id string) Definition {
	vm := Definition{Version: Version, ID: id, CloudInit: spec.CloudInit, GuestAgentEnabled: spec.CloudInit.Docker, Name: spec.Name, VCPUs: spec.VCPUs, MemoryMiB: spec.MemoryMiB,
		DiskGiB: 1, DiskBus: spec.DiskBus, ModernCPU: spec.ModernCPU, GuestFirmware: spec.GuestFirmware,
		SystemDiskStorageID: spec.SystemDiskStorageID,
		NetworkVLAN:         spec.NetworkVLAN, NetworkGeneration: spec.NetworkGeneration, NICModel: spec.Source.Suggested.PrimaryNICModel}
	adapters, _ := spec.Source.Suggested.AdditionalNetworkAdapters.configuration(spec.AdditionalNetworks)
	vm.SetAdditionalNetworkAdapters(adapters)
	return vm
}

func (spec VMImportSpec) Valid(id string) bool {
	if spec.CloudInit.Docker && spec.NetworkVLAN == 0 {
		return false
	}
	if spec.CloudInit != (CloudInit{}) {
		format := DiskImportSourceFormat(spec.Source.Name)
		if spec.Source.Recovery != (RecoverySystemDisk{}) || spec.Source.Export != (VMImportExport{}) || (format != "qcow2" && format != "raw") {
			return false
		}
	}
	if spec.Source.Recovery != (RecoverySystemDisk{}) && (spec.Source.Recovery.VMID == id ||
		spec.NetworkVLAN != 0 || spec.NetworkGeneration != "" || spec.AdditionalNetworks != "") {
		return false
	}
	if _, err := spec.Source.Suggested.AdditionalNetworkAdapters.configuration(spec.AdditionalNetworks); err != nil {
		return false
	}
	return spec.Source.Valid() && (spec.DiskBus == DiskBusSATA || spec.DiskBus == DiskBusVirtIO) &&
		spec.Definition(id).Validate() == nil
}

type VMImportStatus struct {
	State               string `json:"state"`
	VMID                string `json:"vmId,omitempty"`
	VirtualBytes        uint64 `json:"virtualBytes,omitempty"`
	SystemDiskStorageID string `json:"systemDiskStorageId,omitempty"`
	ErrorCode           string `json:"errorCode,omitempty"`
}

func (status VMImportStatus) ValidFor(id string, spec VMImportSpec) bool {
	return status.Valid(id, spec.Source) && (status.State != "completed" || status.SystemDiskStorageID == spec.SystemDiskStorageID)
}

func (status VMImportStatus) Valid(id string, source DiskImportSource) bool {
	if (status.State != "completed" && status.SystemDiskStorageID != "") ||
		(status.SystemDiskStorageID != "" && !ValidID(status.SystemDiskStorageID)) {
		return false
	}
	switch status.State {
	case "pending":
		return status.VMID == "" && status.VirtualBytes == 0 && status.ErrorCode == ""
	case "transferring":
		return source.Export.HostID != "" && status.VMID == "" && status.VirtualBytes == 0 && status.ErrorCode == ""
	case "completed":
		return status.VMID == id && status.VirtualBytes == source.VirtualBytes && status.ErrorCode == ""
	case "failed":
		return status.VMID == "" && status.VirtualBytes == 0 && ValidVMImportError(status.ErrorCode)
	default:
		return false
	}
}

func ValidVMImportError(code string) bool {
	switch code {
	case "invalid_vm_import", "vm_import_unavailable", "vm_import_datastore_unavailable", "vm_import_source", "vm_import_changed", "vm_import_format",
		"vm_import_conflict", "vm_import_failed", "vm_import_package", "vm_import_checksum",
		"vm_firmware_unavailable", "vm_modern_cpu_unavailable", "vm_capacity", "vm_disk_capacity",
		"port_group_plan_changed", "vm_nic_model_unavailable":
		return true
	default:
		return false
	}
}
