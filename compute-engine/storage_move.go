package compute

import (
	"errors"

	"virtualization-platform/storage-engine"
)

var (
	ErrStorageMoveActive      = errors.New("stop the VM before moving its system disk")
	ErrStorageMoveConflict    = errors.New("the VM or storage move changed")
	ErrStorageMoveUnsupported = errors.New("the VM does not have a managed OpenZFS volume")
)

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

// StorageMoveReceipt identifies the source that was retained after cutover.
type StorageMoveReceipt struct {
	OperationID      string              `json:"operationId"`
	PreviousRevision string              `json:"previousRevision"`
	Source           storage.VMVolumeRef `json:"source"`
	Destination      storage.VMVolumeRef `json:"destination"`
}

func (receipt StorageMoveReceipt) valid(active storage.VMVolumeRef) bool {
	return ValidID(receipt.OperationID) && ValidMediaDigest(receipt.PreviousRevision) &&
		receipt.Source.Valid() && receipt.Destination == active && receipt.Source.PoolGUID != active.PoolGUID
}
