package compute

import "errors"

const VMExportDirectory = "/var/lib/bbhyper/vm-exports"

var (
	ErrExportChanged     = errors.New("the VM definition or disk changed")
	ErrExportTPM         = errors.New("portable OVA export of a VM with TPM state is unavailable")
	ErrExportDataDisks   = errors.New("portable OVA export of a VM with disconnected data disks is unavailable")
	ErrExportSource      = errors.New("the VM has no provisioned system disk")
	ErrExportConflict    = errors.New("export identifier is already registered for another request")
	ErrExportUnavailable = errors.New("VM export is unavailable on this host")
)

type VMExport struct {
	VMID         string `json:"vmId"`
	Path         string `json:"path"`
	SHA256       string `json:"sha256"`
	Bytes        int64  `json:"bytes"`
	VirtualBytes uint64 `json:"virtualBytes"`
}

type VMExportSpec struct {
	VMID     string `json:"vmId"`
	Revision string `json:"revision"`
}

func (input VMExportSpec) Valid() bool {
	return ValidID(input.VMID) && ValidMediaDigest(input.Revision)
}

type VMExportArtifact struct {
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

func (a VMExportArtifact) Valid() bool { return a.Bytes > 0 && ValidMediaDigest(a.SHA256) }

type VMExportStatus struct {
	State     string           `json:"state"`
	Artifact  VMExportArtifact `json:"artifact,omitzero"`
	ErrorCode string           `json:"errorCode,omitempty"`
}

func (status VMExportStatus) Valid() bool {
	switch status.State {
	case "pending":
		return status.Artifact == (VMExportArtifact{}) && status.ErrorCode == ""
	case "completed":
		return status.Artifact.Valid() && status.ErrorCode == ""
	case "failed":
		return status.Artifact == (VMExportArtifact{}) && ValidVMExportError(status.ErrorCode)
	default:
		return false
	}
}

func ValidVMExportError(code string) bool {
	switch code {
	case "vm_export_unavailable", "vm_export_conflict", "vm_export_failed", "vm_export_tpm", "vm_export_no_disk", "vm_export_data_disks",
		"vm_export_active", "vm_revision_changed", "vm_disk_capacity", "vm_not_found":
		return true
	default:
		return false
	}
}
