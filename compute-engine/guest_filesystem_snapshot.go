package compute

import (
	"errors"
	"strings"
)

var errFilesystemSnapshotUnavailable = errors.New("filesystem snapshots require a running VM with QEMU Guest Agent and a standalone QCOW2 disk")

func filesystemSnapshotName(id string) string { return "bbh-" + id }

func filesystemSnapshotReceipt(id string) string { return "snapshot-" + id + ".json" }

func parseFilesystemSnapshotJob(job string) (string, string, error) {
	vm, operation, found := strings.Cut(job, "--")
	if !found || !ValidID(vm) || !ValidID(operation) {
		return "", "", errors.New("the snapshot job requires valid VM and operation identifiers")
	}
	return vm, operation, nil
}
