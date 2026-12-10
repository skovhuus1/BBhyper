package compute

import "errors"

var (
	ErrVMDataDiskTransferConflict = errors.New("the data disk or either VM changed")
	ErrVMDataDiskTransferPending  = errors.New("the saved data disk transfer is awaiting recovery")
	ErrVMDataDiskTransferMount    = errors.New("both disk directories must use the same mounted filesystem")
	ErrVMDataDiskTransferAttached = errors.New("disconnect the data disk from its source VM before transferring it")
	ErrVMDataDiskTransferSlots    = errors.New("the destination VM has no free data disk slot")
)

type VMDataDiskTransfer struct {
	SourceVMID     string `json:"sourceVmId"`
	SourceRevision string `json:"sourceRevision"`
	DiskID         string `json:"diskId"`
}

func (transfer VMDataDiskTransfer) Valid(target string) bool {
	return ValidID(transfer.SourceVMID) && transfer.SourceVMID != target &&
		ValidID(transfer.DiskID) && transfer.DiskID != target && transfer.DiskID != transfer.SourceVMID &&
		ValidMediaDigest(transfer.SourceRevision)
}

type VMDataDiskTransferSpec struct {
	VMDataDiskTransfer
	TargetVMID     string
	TargetRevision string
	OperationID    string
}

func (spec VMDataDiskTransferSpec) valid() bool {
	return ValidID(spec.TargetVMID) && ValidID(spec.OperationID) &&
		ValidMediaDigest(spec.TargetRevision) && spec.VMDataDiskTransfer.Valid(spec.TargetVMID)
}
