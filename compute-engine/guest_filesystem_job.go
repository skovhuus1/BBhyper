package compute

// FilesystemSnapshotRequest binds a planned capture to the VM revision observed
// by management before it queued the operation.
type FilesystemSnapshotRequest struct {
	VMID     string `json:"vmId"`
	Revision string `json:"revision"`
	PlanID   string `json:"planId"`
	Keep     int    `json:"keep"`
}

func (request FilesystemSnapshotRequest) Valid() bool {
	return ValidID(request.VMID) && ValidMediaDigest(request.Revision) && ValidID(request.PlanID) && request.Keep > 0
}

type FilesystemSnapshotReceipt struct {
	FilesystemSnapshotRequest
	OperationID string `json:"operationId"`
	Snapshot    string `json:"snapshot"`
}

type FilesystemSnapshotStatus struct {
	State     string                     `json:"state"`
	Receipt   *FilesystemSnapshotReceipt `json:"receipt,omitempty"`
	ErrorCode string                     `json:"errorCode,omitempty"`
}

func (result FilesystemSnapshotStatus) Valid(operation string, input FilesystemSnapshotRequest) bool {
	switch result.State {
	case "pending":
		return result.Receipt == nil && result.ErrorCode == ""
	case "completed":
		return result.ErrorCode == "" && result.Receipt != nil && result.Receipt.OperationID == operation &&
			result.Receipt.FilesystemSnapshotRequest == input && result.Receipt.Snapshot == filesystemSnapshotName(operation)
	case "failed":
		return result.Receipt == nil && FilesystemSnapshotFailure(result.ErrorCode)
	default:
		return false
	}
}

func FilesystemSnapshotFailure(code string) bool {
	switch code {
	case "vm_revision_changed", "snapshot_vm_not_found", "snapshot_guest_unavailable",
		"snapshot_rotation_conflict", "snapshot_failed":
		return true
	default:
		return false
	}
}
