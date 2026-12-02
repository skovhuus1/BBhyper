package compute

import (
	"errors"
	"path"
	"strings"
)

const (
	DiskImportInbox = "/var/lib/bbhyper/content/disk-import"
	importJobUnit   = "bbhyper-vm-import@"
)

var (
	ErrImportUnavailable = errors.New("VM import is unavailable on the destination")
	ErrImportChanged     = errors.New("the selected disk revision has changed")
	ErrImportSource      = errors.New("the disk source is unavailable")
	ErrImportFormat      = errors.New("the disk source does not have a supported standalone format")
	ErrImportConflict    = errors.New("the import identifier is already in use")
)

type DiskImportSource struct {
	Name         string `json:"name"`
	Revision     string `json:"revision"`
	VirtualBytes uint64 `json:"virtualBytes"`
}

type DiskImportPreview struct {
	Source    *DiskImportSource `json:"source,omitempty"`
	ErrorCode string            `json:"errorCode,omitempty"`
}

func DiskImportSourceFormat(name string) string {
	if !validISOComponent(name) || strings.TrimSpace(name) != name {
		return ""
	}
	format := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
	if _, err := diskImportDriver(format); err != nil {
		return ""
	}
	return format
}

func (disk DiskImportSource) Valid() bool {
	image := ImportedDisk{Request: disk.Revision, SourceFormat: DiskImportSourceFormat(disk.Name), VirtualBytes: disk.VirtualBytes}
	return image.valid()
}

type VMImportSpec struct {
	Name              string           `json:"name"`
	VCPUs             uint             `json:"vcpus"`
	MemoryMiB         uint64           `json:"memoryMiB"`
	DiskBus           string           `json:"diskBus"`
	GuestFirmware     GuestFirmware    `json:"guestFirmware,omitzero"`
	NetworkVLAN       uint16           `json:"networkVlan,omitempty"`
	NetworkGeneration string           `json:"networkGeneration,omitempty"`
	Source            DiskImportSource `json:"source"`
}

func (spec VMImportSpec) Definition(id string) Definition {
	return Definition{Version: Version, ID: id, Name: spec.Name, VCPUs: spec.VCPUs, MemoryMiB: spec.MemoryMiB,
		DiskGiB: 1, DiskBus: spec.DiskBus, GuestFirmware: spec.GuestFirmware,
		NetworkVLAN: spec.NetworkVLAN, NetworkGeneration: spec.NetworkGeneration}
}

func (spec VMImportSpec) Valid(id string) bool {
	return spec.Source.Valid() && (spec.DiskBus == DiskBusSATA || spec.DiskBus == DiskBusVirtIO) &&
		spec.Definition(id).Validate() == nil
}

type VMImportStatus struct {
	State        string `json:"state"`
	VMID         string `json:"vmId,omitempty"`
	VirtualBytes uint64 `json:"virtualBytes,omitempty"`
	ErrorCode    string `json:"errorCode,omitempty"`
}

func (status VMImportStatus) Valid(id string, source DiskImportSource) bool {
	switch status.State {
	case "pending":
		return status.VMID == "" && status.VirtualBytes == 0 && status.ErrorCode == ""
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
	case "invalid_vm_import", "vm_import_unavailable", "vm_import_source", "vm_import_changed", "vm_import_format",
		"vm_import_conflict", "vm_import_failed", "vm_firmware_unavailable", "vm_capacity", "vm_disk_capacity", "port_group_plan_changed":
		return true
	default:
		return false
	}
}
