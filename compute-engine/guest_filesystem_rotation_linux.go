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
	Revision string `json:"revision,omitempty"`
	Sequence uint64 `json:"sequence"`
	Keep     int    `json:"keep"`
	Complete bool   `json:"complete,omitempty"`
}

func filesystemRotationRecord(operation string) string { return "rotation-" + operation + ".json" }

// The caller holds the definition lock across capture and retention. A capture
// must have its usual filesystem receipt before it can count toward retention.
func rotateGuestFilesystemSnapshots(ctx context.Context, dir, monitor, invocation string, disk systemDiskLocation, vm Definition, job filesystemSnapshotJob,
	rotation filesystemRotation,
) error {
	identity, err := guestFilesystemSocketIdentity(monitor)
	if err != nil {
		return err
	}
	if err := captureGuestFilesystemSnapshot(ctx, dir, monitor, disk, vm, job.operation, invocation); err != nil {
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
		present := make(map[string]bool, len(medium.Image.Snapshots))
		for _, snapshot := range medium.Image.Snapshots {
			present[snapshot.Name] = true
		}
		for _, snapshot := range snapshots[min(rotation.Keep, len(snapshots)):] {
			if err := requireGuestFilesystemSocket(monitor, identity); err != nil {
				return err
			}
			if err := deleteGuestFilesystemSnapshot(m, snapshot.blockSnapshot); err != nil {
				return err
			}
			delete(present, snapshot.Name)
		}
		return pruneExpiredFilesystemStates(dir, rotation.Plan, present)
	})
	if err != nil {
		return err
	}
	rotation.Complete = true
	return savePrivateJobRecord(dir, filesystemRotationRecord(job.operation), rotation, true)
}

// A retry also reclaims state for disks deleted by an interrupted rotation.
func pruneExpiredFilesystemStates(dir, plan string, present map[string]bool) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var removed bool
	for _, entry := range entries {
		generation, ok := strings.CutPrefix(entry.Name(), snapshotStatePrefix)
		if !ok || !entry.IsDir() || !ValidID(generation) || present[filesystemSnapshotName(generation)] {
			continue
		}
		var rotation filesystemRotation
		if err := readPrivateJobRecord(dir, filesystemRotationRecord(generation), &rotation); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if rotation.Plan != plan {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if !trustedImportDir(path) {
			return os.ErrPermission
		}
		if err := os.RemoveAll(path); err != nil {
			return err
		}
		removed = true
	}
	if removed {
		return SyncDefinitions(dir)
	}
	return nil
}

func reserveFilesystemRotation(dir string, job filesystemSnapshotJob) (filesystemRotation, error) {
	record := filesystemRotationRecord(job.operation)
	captureReceipt := filesystemSnapshotReceipt(job.operation)
	head := "rotation-plan-" + job.plan + ".json"
	var latest uint64
	if err := readPrivateJobRecord(dir, head, &latest); err != nil && !errors.Is(err, os.ErrNotExist) {
		return filesystemRotation{}, err
	}
	rotation, err := readFilesystemRotation(dir, job)
	if err == nil {
		if !rotation.Complete && rotation.Sequence != latest {
			return filesystemRotation{}, fmt.Errorf("%w: a newer operation superseded this rotation", errFilesystemRotationConflict)
		}
		return rotation, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return filesystemRotation{}, err
	}

	if _, err := os.Lstat(filepath.Join(dir, captureReceipt)); err == nil {
		return filesystemRotation{}, fmt.Errorf("%w: a confirmed snapshot cannot be adopted into a plan", errFilesystemRotationConflict)
	} else if !errors.Is(err, os.ErrNotExist) {
		return filesystemRotation{}, err
	}
	if latest == ^uint64(0) {
		return filesystemRotation{}, errors.New("snapshot plan sequence exhausted")
	}
	rotation = filesystemRotation{Plan: job.plan, Revision: job.revision, Sequence: latest + 1, Keep: job.keep}
	if err := savePrivateJobRecord(dir, head, rotation.Sequence, true); err != nil {
		return filesystemRotation{}, err
	}
	return rotation, writePrivateJobRecord(dir, record, rotation)
}

func readFilesystemRotation(dir string, job filesystemSnapshotJob) (filesystemRotation, error) {
	var rotation filesystemRotation
	if err := readPrivateJobRecord(dir, filesystemRotationRecord(job.operation), &rotation); err != nil {
		return filesystemRotation{}, err
	}
	if rotation.Plan != job.plan || rotation.Revision != job.revision || rotation.Keep != job.keep || rotation.Sequence == 0 {
		return filesystemRotation{}, errFilesystemRotationConflict
	}
	return rotation, nil
}

type rotationSnapshot struct {
	blockSnapshot
	Sequence     uint64
	Complete     bool
	StatePresent bool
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
		capture, err := readFilesystemCaptureReceipt(dir, operation)
		if errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		if snapshot.ID == "" || (capture.ID != "" && capture.ID != snapshot.ID) || rotation.Sequence == 0 || seen[rotation.Sequence] {
			return nil, errors.New("conflicting snapshot rotation evidence")
		}
		seen[rotation.Sequence] = true
		confirmed = append(confirmed, rotationSnapshot{blockSnapshot: snapshot, Sequence: rotation.Sequence,
			Complete: rotation.Complete, StatePresent: capture.ID != ""})
	}
	slices.SortFunc(confirmed, func(a, b rotationSnapshot) int { return cmp.Compare(b.Sequence, a.Sequence) })
	return confirmed, nil
}
