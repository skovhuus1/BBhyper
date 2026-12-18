package compute

import (
	"errors"
	"strconv"
	"strings"
	"unicode"
)

// FilesystemSnapshotRestoreRequest identifies the source generation and the new
// VM. Its source revision protects the hardware settings used for restoration.
type FilesystemSnapshotRestoreRequest struct {
	// Only present for a separately authorized in-place operation.
	ReplaceOperationID string `json:"replaceOperationId,omitempty"`
	SourceVMID         string `json:"sourceVmId"`
	SourceRevision     string `json:"sourceRevision"`
	GenerationID       string `json:"generationId"`
	VMID               string `json:"vmId"`
	Name               string `json:"name"`
}

func (request FilesystemSnapshotRestoreRequest) OperationID() string {
	if request.ReplaceOperationID != "" {
		return request.ReplaceOperationID
	}
	return request.VMID
}

func (request FilesystemSnapshotRestoreRequest) Valid() bool {
	if request.ReplaceOperationID != "" {
		if !ValidID(request.ReplaceOperationID) || request.ReplaceOperationID == request.VMID || request.VMID != request.SourceVMID {
			return false
		}
	} else if request.VMID == request.SourceVMID {
		return false
	}
	return ValidID(request.SourceVMID) && ValidMediaDigest(request.SourceRevision) && ValidID(request.GenerationID) &&
		ValidID(request.VMID) && request.Name != "" && len(request.Name) <= 160 &&
		request.Name == strings.TrimSpace(request.Name) && strings.IndexFunc(request.Name, unicode.IsControl) == -1
}

type FilesystemSnapshotRestoreReceipt struct {
	FilesystemSnapshotRestoreRequest
	VirtualBytes uint64 `json:"virtualBytes"`
}

// Percent applies only to the current QEMU operation. A missing measurement
// must never imply that the disk is empty or that the restore has finished.
type SnapshotRestoreProgress struct {
	Stage   string `json:"stage"`
	Percent *int   `json:"percent,omitempty"`
}

func (p SnapshotRestoreProgress) Valid() bool {
	switch p.Stage {
	case "prepare", "stage", "publish":
		return p.Percent == nil
	case "copy", "verify":
		return p.Percent == nil || (*p.Percent >= 0 && *p.Percent <= 100)
	}
	return false
}

type FilesystemSnapshotRestoreStatus struct {
	Progress  *SnapshotRestoreProgress          `json:"progress,omitempty"`
	State     string                            `json:"state"`
	Receipt   *FilesystemSnapshotRestoreReceipt `json:"receipt,omitempty"`
	ErrorCode string                            `json:"errorCode,omitempty"`
}

func (status FilesystemSnapshotRestoreStatus) Valid(input FilesystemSnapshotRestoreRequest) bool {
	if status.Progress != nil && (status.State != "pending" || !status.Progress.Valid()) {
		return false
	}
	switch status.State {
	case "pending":
		return status.Receipt == nil && status.ErrorCode == ""
	case "completed":
		return status.ErrorCode == "" && status.Receipt != nil && status.Receipt.FilesystemSnapshotRestoreRequest == input &&
			(ImportedDisk{VirtualBytes: status.Receipt.VirtualBytes}).validBytes()
	case "failed":
		return status.Receipt == nil && FilesystemSnapshotRestoreFailure(status.ErrorCode)
	default:
		return false
	}
}

func FilesystemSnapshotRestoreFailure(code string) bool {
	switch code {
	case "snapshot_restore_conflict", "snapshot_restore_source_running", "snapshot_restore_source_changed",
		"snapshot_restore_source_missing", "snapshot_restore_generation_unavailable", "snapshot_restore_unavailable",
		"snapshot_restore_failed", "vm_modern_cpu_unavailable", "vm_disk_capacity":
		return true
	default:
		return false
	}
}

var errFilesystemSnapshotUnavailable = errors.New("filesystem snapshots require a running VM with QEMU Guest Agent and a standalone QCOW2 disk")
var errFilesystemSnapshotRevision = errors.New("the VM definition changed before the snapshot")
var errFilesystemRotationConflict = errors.New("the snapshot operation is already bound to another rotation")
var errFilesystemRestoreSourceChanged = errors.New("the source VM changed before snapshot restoration")
var errFilesystemRestoreGeneration = errors.New("the selected generation is unavailable on the source disk")
var errFilesystemRestoreUnsupported = errors.New("snapshot restoration requires a local QCOW2 disk and compatible guest firmware state")

func filesystemSnapshotName(id string) string { return "bbh-" + id }

func filesystemSnapshotReceipt(id string) string { return "snapshot-" + id + ".json" }

type filesystemSnapshotJob struct {
	vm, operation, plan, revision string
	keep                          int
}

func parseFilesystemSnapshotJob(instance string) (filesystemSnapshotJob, error) {
	parts := strings.Split(instance, "--")
	if (len(parts) != 2 && len(parts) != 4) || !ValidID(parts[0]) || !ValidID(parts[1]) {
		return filesystemSnapshotJob{}, errors.New("the snapshot job requires valid VM and operation identifiers")
	}
	job := filesystemSnapshotJob{vm: parts[0], operation: parts[1]}
	if len(parts) == 4 {
		keep, err := strconv.Atoi(parts[3])
		if !ValidID(parts[2]) || err != nil || keep < 1 || strconv.Itoa(keep) != parts[3] {
			return filesystemSnapshotJob{}, errors.New("the rolling snapshot job requires a valid plan and positive retention count")
		}
		job.plan, job.keep = parts[2], keep
	}
	return job, nil
}
