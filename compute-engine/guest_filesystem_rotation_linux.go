//go:build linux

package compute

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type filesystemRotation struct {
	Plan     string `json:"plan"`
	Sequence uint64 `json:"sequence"`
	Keep     int    `json:"keep"`
	Complete bool   `json:"complete,omitempty"`
}

func filesystemRotationRecord(operation string) string { return "rotation-" + operation + ".json" }

// The caller holds the definition lock across capture and retention. A capture
// must have its usual filesystem receipt before it can count toward retention.
func rotateGuestFilesystemSnapshots(ctx context.Context, dir, monitor, disk, invocation string, job filesystemSnapshotJob,
	rotation filesystemRotation,
) error {
	identity, err := guestFilesystemSocketIdentity(monitor)
	if err != nil {
		return err
	}
	if err := captureGuestFilesystemSnapshot(ctx, dir, monitor, disk, job.vm, job.operation, invocation); err != nil {
		return err
	}
	err = withGuestFilesystemDisk(ctx, monitor, disk, job.vm, identity, func(m *qmp, medium blockMedium) error {
		snapshots, err := confirmedRotationSnapshots(dir, rotation.Plan, medium.Image.Snapshots)
		if err != nil {
			return err
		}
		if len(snapshots) == 0 || snapshots[0].Sequence != rotation.Sequence ||
			snapshots[0].Name != filesystemSnapshotName(job.operation) {
			return errors.New("retention requires the newly confirmed snapshot on the active system disk")
		}
		for _, snapshot := range snapshots[min(rotation.Keep, len(snapshots)):] {
			if err := requireGuestFilesystemSocket(monitor, identity); err != nil {
				return err
			}
			args := map[string]string{"device": systemDiskNode, "id": snapshot.ID, "name": snapshot.Name}
			var deleted blockSnapshot
			if err := m.callWith("blockdev-snapshot-delete-internal-sync", args, &deleted); err != nil {
				return fmt.Errorf("expire snapshot %s: %w", snapshot.Name, err)
			}
			if deleted != snapshot.blockSnapshot {
				return fmt.Errorf("QEMU returned a different snapshot while expiring %s", snapshot.Name)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	rotation.Complete = true
	return savePrivateJobRecord(dir, filesystemRotationRecord(job.operation), rotation, true)
}

func reserveFilesystemRotation(dir string, job filesystemSnapshotJob) (filesystemRotation, error) {
	record := filesystemRotationRecord(job.operation)
	captureReceipt := filesystemSnapshotReceipt(job.operation)
	head := "rotation-plan-" + job.plan + ".json"
	var rotation filesystemRotation
	var latest uint64
	if err := readPrivateJobRecord(dir, head, &latest); err != nil && !errors.Is(err, os.ErrNotExist) {
		return rotation, err
	}
	if err := readPrivateJobRecord(dir, record, &rotation); err == nil {
		if rotation.Plan != job.plan || rotation.Keep != job.keep || rotation.Sequence == 0 {
			return filesystemRotation{}, errors.New("the snapshot operation is already bound to another rotation")
		}
		if !rotation.Complete && rotation.Sequence != latest {
			return filesystemRotation{}, errors.New("a newer operation superseded this snapshot rotation")
		}
		return rotation, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return filesystemRotation{}, err
	}

	if _, err := os.Lstat(filepath.Join(dir, captureReceipt)); err == nil {
		return filesystemRotation{}, errors.New("a confirmed snapshot cannot be adopted into a retention plan")
	} else if !errors.Is(err, os.ErrNotExist) {
		return filesystemRotation{}, err
	}
	if latest == ^uint64(0) {
		return filesystemRotation{}, errors.New("snapshot plan sequence exhausted")
	}
	rotation = filesystemRotation{Plan: job.plan, Sequence: latest + 1, Keep: job.keep}
	if err := savePrivateJobRecord(dir, head, rotation.Sequence, true); err != nil {
		return filesystemRotation{}, err
	}
	return rotation, writePrivateJobRecord(dir, record, rotation)
}

type rotationSnapshot struct {
	blockSnapshot
	Sequence uint64
}

func confirmedRotationSnapshots(dir, plan string, diskSnapshots []blockSnapshot) ([]rotationSnapshot, error) {
	var confirmed []rotationSnapshot
	seen := make(map[uint64]bool)
	for _, snapshot := range diskSnapshots {
		operation, managed := strings.CutPrefix(snapshot.Name, "bbh-")
		if !managed || !ValidID(operation) {
			continue
		}
		var rotation filesystemRotation
		if err := readPrivateJobRecord(dir, filesystemRotationRecord(operation), &rotation); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		if rotation.Plan != plan {
			continue
		}
		var name string
		if err := readPrivateJobRecord(dir, filesystemSnapshotReceipt(operation), &name); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		if snapshot.ID == "" || name != snapshot.Name || rotation.Sequence == 0 || seen[rotation.Sequence] {
			return nil, errors.New("conflicting snapshot rotation evidence")
		}
		seen[rotation.Sequence] = true
		confirmed = append(confirmed, rotationSnapshot{blockSnapshot: snapshot, Sequence: rotation.Sequence})
	}
	slices.SortFunc(confirmed, func(a, b rotationSnapshot) int { return cmp.Compare(b.Sequence, a.Sequence) })
	return confirmed, nil
}
