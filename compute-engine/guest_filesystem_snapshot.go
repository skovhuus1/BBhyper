package compute

import (
	"errors"
	"strconv"
	"strings"
)

// FilesystemSnapshotRestoreRequest identifies the source generation and the new
// VM. Its source revision protects the hardware settings used for restoration.
type FilesystemSnapshotRestoreRequest struct {
	SourceVMID     string `json:"sourceVmId"`
	SourceRevision string `json:"sourceRevision"`
	GenerationID   string `json:"generationId"`
	VMID           string `json:"vmId"`
	Name           string `json:"name"`
}

var errFilesystemSnapshotUnavailable = errors.New("filesystem snapshots require a running VM with QEMU Guest Agent and a standalone QCOW2 disk")
var errFilesystemSnapshotRevision = errors.New("the VM definition changed before the snapshot")
var errFilesystemRotationConflict = errors.New("the snapshot operation is already bound to another rotation")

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
