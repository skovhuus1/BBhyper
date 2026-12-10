package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const vmVolumeCopyOwner = "org.bbhyper:vm-copy"

var ErrVMVolumeCopyVerification = errors.New("the OpenZFS volume copy differs from its source")

type VMVolumeCopy struct {
	VMVolume
	CheckpointGUID string
}

// CopyVMVolume copies an offline VM system disk and its snapshots to an empty
// destination. The source remains available until the caller switches the VM
// definition. The caller holds the source disk lock and guards cutover with
// the VM definition lock.
func CopyVMVolume(ctx context.Context, vmID, operation string, source VMVolumeRef, destination string,
	size uint64, requirements VMStorageRequirements,
) (VMVolumeCopy, error) {
	copy, err := StageVMVolumeHistory(ctx, vmID, operation, source, destination, size, requirements)
	if err != nil {
		return VMVolumeCopy{}, err
	}
	if err := verifyVMVolumeCopy(ctx, vmID, source, copy.Ref, size); err != nil {
		return VMVolumeCopy{}, err
	}
	return copy, nil
}

// StageVMVolumeHistory replicates an operation-owned ZFS checkpoint and the
// earlier snapshots. The destination head represents the checkpoint, so a
// live source still requires block synchronization before it can be switched.
// The caller prevents concurrent changes to the disk's snapshot history.
func StageVMVolumeHistory(ctx context.Context, vmID, operation string, source VMVolumeRef, destination string,
	size uint64, requirements VMStorageRequirements,
) (VMVolumeCopy, error) {
	if !operationID.MatchString(operation) || !source.Valid() || source.PoolGUID == destination ||
		!ValidVMVolumeSize(size) || !requirements.Valid() {
		return VMVolumeCopy{}, ErrZFSChangeBlocked
	}
	from, err := findVMVolumeTarget(ctx, source.PoolGUID, vmID)
	if err != nil {
		return VMVolumeCopy{}, err
	}
	to, err := findVMVolumeTarget(ctx, destination, vmID)
	if err != nil {
		return VMVolumeCopy{}, err
	}
	original, err := from.read(ctx, source.VolumeGUID)
	if err != nil {
		return VMVolumeCopy{}, err
	}
	if original.SizeBytes != size || original.ReadOnly {
		return VMVolumeCopy{}, ErrVMVolumeChanged
	}
	if !requirements.allowsPool(destination) {
		return VMVolumeCopy{}, ErrVMStoragePolicyMismatch
	}
	reserved, err := to.plannedRefreservation(ctx, size)
	if err != nil {
		return VMVolumeCopy{}, err
	}
	replica, err := to.read(ctx, "")
	switch {
	case errors.Is(err, ErrVMVolumeNotFound):
		snapshots, err := from.copySnapshotBytes(ctx)
		if err != nil {
			return VMVolumeCopy{}, err
		}
		if snapshots > math.MaxUint64-reserved {
			return VMVolumeCopy{}, ErrVMVolumeCapacity
		}
		if err := to.checkCurrentStoragePolicy(ctx, requirements.VMStorageConstraints, reserved+snapshots); err != nil {
			return VMVolumeCopy{}, err
		}
		if err := from.ensureCopySnapshot(ctx, operation); err != nil {
			return VMVolumeCopy{}, err
		}
		failed := copyZFSStream(ctx, from.tool, from.copySnapshot(operation), to.name, vmID, operation)
		replica, err = to.read(ctx, "")
		if transferErr := errors.Join(failed, err); transferErr != nil {
			return VMVolumeCopy{}, fmt.Errorf("%w: %v", ErrZFSUnconfirmed, transferErr)
		}
	case err != nil:
		return VMVolumeCopy{}, err
	}
	if replica.SizeBytes != size || replica.ReadOnly {
		return VMVolumeCopy{}, ErrVMVolumeChanged
	}
	if owned, err := to.copyProperty(ctx, to.name); err != nil {
		return VMVolumeCopy{}, err
	} else if owned != operation {
		return VMVolumeCopy{}, ErrVMVolumeChanged
	}
	if owned, err := from.copyProperty(ctx, from.copySnapshot(operation)); err != nil {
		return VMVolumeCopy{}, err
	} else if owned != operation {
		return VMVolumeCopy{}, ErrVMVolumeChanged
	}
	reservation, err := to.refreservation(ctx)
	if err != nil {
		return VMVolumeCopy{}, err
	}
	if reservation < reserved {
		if err := to.checkCurrentStoragePolicy(ctx, requirements.VMStorageConstraints, reserved-reservation); err != nil {
			return VMVolumeCopy{}, err
		}
		if err := to.setRefreservation(ctx, reserved); err != nil {
			return VMVolumeCopy{}, err
		}
	}
	if err := to.checkCurrentStoragePolicy(ctx, requirements.VMStorageConstraints, 0); err != nil {
		return VMVolumeCopy{}, err
	}
	fromSnaps, err := from.copySnapshotGUIDs(ctx)
	if err != nil {
		return VMVolumeCopy{}, err
	}
	toSnaps, err := to.copySnapshotGUIDs(ctx)
	if err != nil {
		return VMVolumeCopy{}, err
	}
	checkpointGUID := fromSnaps[copySnapshotTag(operation)]
	if checkpointGUID == "" || !maps.Equal(fromSnaps, toSnaps) {
		return VMVolumeCopy{}, ErrVMVolumeCopyVerification
	}
	return VMVolumeCopy{VMVolume: replica, CheckpointGUID: checkpointGUID}, nil
}

func copySnapshotTag(operation string) string { return "bbhyper-copy-" + operation }

func (target vmVolumeTarget) copySnapshotBytes(ctx context.Context) (uint64, error) {
	raw, err := runZFSQuery(ctx, 3*time.Second, target.tool, "get", "-Hp", "-o", "value", "usedbysnapshots", target.name)
	if err != nil || target.checkPool(ctx) != nil {
		return 0, ErrZFSUnavailable
	}
	used, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil {
		return 0, ErrZFSUnavailable
	}
	return used, nil
}

func (target vmVolumeTarget) copySnapshot(operation string) string {
	return target.name + "@" + copySnapshotTag(operation)
}

func (target vmVolumeTarget) ensureCopySnapshot(ctx context.Context, operation string) error {
	return target.ensureOperationSnapshot(ctx, copySnapshotTag(operation), operation)
}

func (target vmVolumeTarget) ensureOperationSnapshot(ctx context.Context, tag, operation string) error {
	snapshot := target.name + "@" + tag
	found, err := target.copyProperty(ctx, snapshot)
	if errors.Is(err, ErrVMVolumeNotFound) {
		_, _ = runZFSQuery(ctx, 10*time.Second, target.tool, "snapshot", "-o", vmVolumeCopyOwner+"="+operation, snapshot)
		found, err = target.copyProperty(ctx, snapshot)
	}
	if err != nil {
		return err
	}
	if found != operation {
		return ErrVMVolumeChanged
	}
	return nil
}

func (target vmVolumeTarget) copyProperty(ctx context.Context, name string) (string, error) {
	return target.moveProperty(ctx, vmVolumeCopyOwner, name)
}

func (target vmVolumeTarget) moveProperty(ctx context.Context, property, name string) (string, error) {
	data, err := runZFSQuery(ctx, 3*time.Second, target.tool, "get", "-Hp", "-o", "value,source", property, name)
	if verify := target.checkPool(ctx); verify != nil {
		return "", verify
	}
	if err != nil {
		if zfsMissing(err) {
			return "", ErrVMVolumeNotFound
		}
		return "", ErrZFSUnavailable
	}
	value, source, ok := strings.Cut(strings.TrimSuffix(string(data), "\n"), "\t")
	if ok && value == "-" && source == "-" {
		return "", nil
	}
	if !ok || source != "local" || !operationID.MatchString(value) {
		return "", ErrVMVolumeChanged
	}
	return value, nil
}

func (target vmVolumeTarget) copySnapshotGUIDs(ctx context.Context) (map[string]string, error) {
	data, err := runZFSQuery(ctx, 5*time.Second, target.tool, "list", "-Hp", "-d", "1", "-t", "snapshot", "-o", "name,guid", target.name)
	if err != nil || target.checkPool(ctx) != nil {
		return nil, ErrZFSUnavailable
	}
	result := make(map[string]string)
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		name, guid, ok := strings.Cut(line, "\t")
		tag, belongs := strings.CutPrefix(name, target.name+"@")
		if !ok || !belongs || tag == "" || !ValidZFSGUID(guid) || result[tag] != "" {
			return nil, ErrZFSUnavailable
		}
		result[tag] = guid
	}
	return result, nil
}

func copyZFSStream(ctx context.Context, tool, snapshot, target, vmID, operation string) error {
	send := exec.CommandContext(ctx, tool, "send", "-Rwh", snapshot)
	receive := exec.CommandContext(ctx, tool, "receive", "-u",
		"-o", "volmode=dev", "-o", vmVolumeOwner+"="+vmID, "-o", vmVolumeCopyOwner+"="+operation, target)
	_, err := transferZFSStream(send, receive, false)
	return err
}

func transferZFSStream(send, receive *exec.Cmd, measure bool) (uint64, error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return 0, err
	}
	defer reader.Close()
	defer writer.Close()
	counter := zfsStreamCounter{writer: writer}
	send.Stdout = writer
	if measure {
		send.Stdout = &counter
	}
	receive.Stdin = reader
	var sendLog, receiveLog bytes.Buffer
	send.Stderr, receive.Stderr = &sendLog, &receiveLog
	if err := receive.Start(); err != nil {
		return 0, err
	}
	reader.Close()
	sendErr := send.Start()
	if !measure {
		writer.Close()
	}
	if sendErr == nil {
		sendErr = send.Wait()
	}
	writer.Close()
	if err := errors.Join(sendErr, receive.Wait()); err != nil {
		return 0, fmt.Errorf("%w: send %s; receive %s", err, strings.TrimSpace(sendLog.String()), strings.TrimSpace(receiveLog.String()))
	}
	return counter.bytes, nil
}

type zfsStreamCounter struct {
	writer io.Writer
	bytes  uint64
}

func (counter *zfsStreamCounter) Write(data []byte) (int, error) {
	n, err := counter.writer.Write(data)
	counter.bytes += uint64(n)
	return n, err
}

func verifyVMVolumeCopy(ctx context.Context, id string, source, destination VMVolumeRef, size uint64) error {
	left, err := OpenVMVolumeForRead(ctx, id, source, size)
	if err != nil {
		return err
	}
	defer left.Close()
	right, err := OpenVMVolumeForRead(ctx, id, destination, size)
	if err != nil {
		return err
	}
	defer right.Close()
	original, copied := make([]byte, 1<<20), make([]byte, 1<<20)
	for remaining := size; remaining > 0; {
		if err := ctx.Err(); err != nil {
			return err
		}
		length := min(remaining, uint64(len(original)))
		if _, err := io.ReadFull(left, original[:length]); err != nil {
			return err
		}
		if _, err := io.ReadFull(right, copied[:length]); err != nil {
			return err
		}
		if !bytes.Equal(original[:length], copied[:length]) {
			return ErrVMVolumeCopyVerification
		}
		remaining -= length
	}
	return nil
}
