package compute

import (
	"errors"
	"strings"
	"unicode"
)

var (
	ErrDataDiskRemovalConflict   = errors.New("the data disk or the approved VM configuration changed")
	ErrDataDiskRemovalActive     = errors.New("stop the VM before removing its data disk")
	ErrDataDiskRemovalConnected  = errors.New("disconnect the data disk before removing it")
	ErrDataDiskRemovalSnapshots  = errors.New("the data disk still contains internal snapshots")
	ErrDataDiskRemovalProtected  = errors.New("the VM is protected from deletion")
	ErrDataDiskRemovalPending    = errors.New("the data disk removal needs to be completed")
	ErrDataDiskRemovalInProgress = errors.New("another operation cannot run until data disk removal completes")
)

type VMDataDiskRemoval struct {
	DiskID      string `json:"diskId"`
	ConfirmName string `json:"confirmName"`
}

func (removal VMDataDiskRemoval) Valid(vmID string) bool {
	return ValidID(vmID) && ValidID(removal.DiskID) && removal.DiskID != vmID &&
		strings.TrimSpace(removal.ConfirmName) != "" && len(removal.ConfirmName) <= 160 &&
		strings.IndexFunc(removal.ConfirmName, unicode.IsControl) == -1
}

type VMDataDiskRemovalSpec struct {
	VMDataDiskRemoval
	VMID        string
	Revision    string
	OperationID string
}

func (spec VMDataDiskRemovalSpec) valid() bool {
	return spec.VMDataDiskRemoval.Valid(spec.VMID) && ValidID(spec.OperationID) && ValidMediaDigest(spec.Revision)
}

// releaseVMDataDisk updates references after the underlying disk operation has
// reserved the VM. Never discard an unfinished move's recovery information.
func releaseVMDataDisk(vm Definition, disk VMDataDisk, operationID string) (Definition, error) {
	if vm.FileStorageMove.FileMove.DataDiskID == disk.ID {
		if !vm.FileStorageMove.SourceReleased {
			return Definition{}, ErrVMStorageMoveInProgress
		}
		vm.FileStorageMove = StorageMoveReceipt{}
	}
	vm.DataDisks[disk.Slot-1] = VMDataDisk{}
	vm.LastEditID = operationID
	vm.setDataDiskConnectionVersion()
	return vm, nil
}
