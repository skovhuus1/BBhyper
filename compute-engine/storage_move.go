package compute

import (
	"errors"
	"slices"

	"virtualization-platform/storage-engine"
)

var (
	ErrStorageMoveActive        = errors.New("stop the VM before moving its system disk")
	ErrStorageMoveConflict      = errors.New("the VM or storage move changed")
	ErrStorageMoveUnsupported   = errors.New("the VM does not have a managed OpenZFS volume")
	ErrStorageMoveUnavailable   = errors.New("the VM storage move service is unavailable")
	ErrVMStorageMoveInProgress  = errors.New("a live system disk move is in progress")
	ErrLiveStorageMoveStopped   = errors.New("the VM stopped before the live system disk move completed")
	ErrLiveStorageMoveInactive  = errors.New("start the VM before requesting a live system disk move")
	ErrLiveStorageMoveCommitted = errors.New("the live system disk move reached cutover")
)

var ErrVMBackupReplacementInProgress = errors.New("a backup replacement is publishing for this VM")

type StorageMoveInput struct {
	OperationID         string                        `json:"operationId"`
	Revision            string                        `json:"revision"`
	DestinationPoolGUID string                        `json:"destinationPoolGuid"`
	Requirements        storage.VMStorageRequirements `json:"requirements"`
}

func (input StorageMoveInput) Valid(id string) bool {
	return ValidID(id) && ValidID(input.OperationID) && ValidMediaDigest(input.Revision) &&
		storage.ValidZFSGUID(input.DestinationPoolGUID) && input.Requirements.Valid()
}

type StorageMoveSpec struct {
	VMID       string `json:"vmId"`
	Generation uint32 `json:"generation,omitempty"`
	Live       bool   `json:"live,omitempty"`
	Cancel     bool   `json:"cancel,omitempty"`
	StorageMoveInput
}

func (input StorageMoveSpec) Valid(operation string) bool {
	return input.OperationID == operation && input.StorageMoveInput.Valid(input.VMID) && (!input.Cancel || input.Live)
}

func (input StorageMoveSpec) sameMove(other StorageMoveSpec) bool {
	return input.Live == other.Live && input.VMID == other.VMID && input.OperationID == other.OperationID && input.Revision == other.Revision &&
		input.DestinationPoolGUID == other.DestinationPoolGUID && input.Requirements.VMStorageConstraints == other.Requirements.VMStorageConstraints &&
		slices.Equal(input.Requirements.PoolGUIDs, other.Requirements.PoolGUIDs)
}

type StorageMoveStatus struct {
	State     string             `json:"state"`
	Move      StorageMoveReceipt `json:"move,omitzero"`
	ErrorCode string             `json:"errorCode,omitempty"`
}

func (status StorageMoveStatus) Valid(spec StorageMoveSpec) bool {
	empty := status.Move == (StorageMoveReceipt{})
	switch status.State {
	case "pending":
		return empty && status.ErrorCode == ""
	case "canceled":
		return spec.Live && empty && status.ErrorCode == ""
	case "completed":
		return status.ErrorCode == "" && status.matchesMove(spec) && status.Move.SourceReleased
	case "paused":
		if status.ErrorCode == "vm_storage_move_source_in_use" || status.ErrorCode == "vm_storage_move_release_unconfirmed" {
			return status.matchesMove(spec) && !status.Move.SourceReleased
		}
		return empty && (status.ErrorCode == "vm_disk_capacity" || status.ErrorCode == "vm_storage_policy_mismatch" ||
			status.ErrorCode == "vm_storage_move_unknown" || status.ErrorCode == "vm_ownership_unconfirmed")
	case "failed":
		return empty && ValidStorageMoveError(status.ErrorCode)
	default:
		return false
	}
}

func (status StorageMoveStatus) matchesMove(spec StorageMoveSpec) bool {
	return status.Move.valid(status.Move.Destination) && status.Move.OperationID == spec.OperationID &&
		status.Move.PreviousRevision == spec.Revision && status.Move.Destination.PoolGUID == spec.DestinationPoolGUID &&
		(status.Move.SourceSealGUID != "") == spec.Live
}

func ValidStorageMoveError(code string) bool {
	switch code {
	case "vm_storage_move_active", "vm_storage_live_inactive", "vm_storage_live_guest_stopped",
		"vm_storage_move_conflict", "vm_storage_move_unsupported", "vm_storage_move_unavailable",
		"vm_storage_move_verification", "vm_storage_move_failed", "vm_not_found":
		return true
	default:
		return false
	}
}

// StorageMoveReceipt records cutover before the source is released.
type StorageMoveReceipt struct {
	OperationID      string              `json:"operationId"`
	PreviousRevision string              `json:"previousRevision"`
	Source           storage.VMVolumeRef `json:"source"`
	Destination      storage.VMVolumeRef `json:"destination"`
	CheckpointGUID   string              `json:"checkpointGuid"`
	SourceSealGUID   string              `json:"sourceSealGuid,omitempty"`
	SourceReleased   bool                `json:"sourceReleased,omitempty"`
}

func (receipt StorageMoveReceipt) valid(active storage.VMVolumeRef) bool {
	return ValidID(receipt.OperationID) && ValidMediaDigest(receipt.PreviousRevision) &&
		receipt.Source.Valid() && receipt.Destination == active && receipt.Source.PoolGUID != active.PoolGUID &&
		storage.ValidZFSGUID(receipt.CheckpointGUID) &&
		(receipt.SourceSealGUID == "" || (storage.ValidZFSGUID(receipt.SourceSealGUID) && receipt.SourceSealGUID != receipt.CheckpointGUID))
}
