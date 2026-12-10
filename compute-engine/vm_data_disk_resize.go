package compute

import "errors"

var (
	ErrDataDiskResizeInProgress = errors.New("a data disk resize needs to be completed")
	ErrDataDiskResizeConflict   = errors.New("the data disk resize does not match the saved request")
	ErrDataDiskResizeState      = errors.New("the data disk is unavailable in the current VM state")
)

type VMDataDiskResize struct {
	OperationID string
	Revision    string
	DiskID      string
	SizeGiB     uint64
}

func (request VMDataDiskResize) Valid(vmID string) bool {
	return ValidID(vmID) && ValidID(request.OperationID) && ValidID(request.DiskID) && request.DiskID != vmID &&
		ValidMediaDigest(request.Revision) && ValidDiskGiB(request.SizeGiB)
}
