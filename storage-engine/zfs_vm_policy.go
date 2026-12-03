package storage

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func CheckVMVolumeStoragePolicy(ctx context.Context, vmID string, ref VMVolumeRef, bytes uint64, constraints VMStorageConstraints) error {
	if !ref.Valid() || !validVMVolumeSize(bytes) || !constraints.Valid() {
		return ErrZFSChangeBlocked
	}
	target, err := findVMVolumeTarget(ctx, ref.PoolGUID, vmID)
	if err != nil {
		return err
	}
	volume, err := target.read(ctx, ref.VolumeGUID)
	if err != nil {
		return err
	}
	if volume.ReadOnly || volume.SizeBytes != bytes {
		return ErrVMVolumeChanged
	}
	return target.checkCurrentStoragePolicy(ctx, constraints, 0)
}

func (target vmVolumeTarget) checkCurrentStoragePolicy(ctx context.Context, constraints VMStorageConstraints, allocation uint64) error {
	available, writable := zfsVMVolumeCapacity(ctx, []string{target.pool.Name})[target.pool.Name]
	if !writable {
		return ErrZFSChangeBlocked
	}
	return target.checkStoragePolicy(ctx, constraints, available, allocation)
}

// Reserve the native space before changing the size. If interrupted after
// reserving, the next attempt can use the reservation already on the volume.
func (target vmVolumeTarget) reservePolicyGrowth(ctx context.Context, volume VMVolume, to uint64, constraints VMStorageConstraints) error {
	before, err := target.refreservation(ctx)
	if err != nil {
		return err
	}
	wanted, err := target.plannedRefreservation(ctx, to)
	if err != nil {
		return err
	}
	if wanted <= before {
		return target.checkCurrentStoragePolicy(ctx, constraints, 0)
	}
	if err := target.checkCurrentStoragePolicy(ctx, constraints, wanted-before); err != nil {
		return err
	}
	if err := target.setRefreservation(ctx, wanted); err != nil {
		return err
	}
	if err := target.checkCurrentStoragePolicy(ctx, constraints, 0); err != nil {
		// Lowering the new reservation is safe while the original size is intact.
		current, verify := target.read(ctx, volume.Ref.VolumeGUID)
		if verify != nil || current.SizeBytes != volume.SizeBytes {
			return ErrZFSUnconfirmed
		}
		if currentReservation, verify := target.refreservation(ctx); verify != nil || currentReservation != wanted {
			return ErrZFSUnconfirmed
		}
		if restore := target.setRefreservation(ctx, before); restore != nil {
			return ErrZFSUnconfirmed
		}
		return err
	}
	return nil
}

func (target vmVolumeTarget) plannedRefreservation(ctx context.Context, bytes uint64) (uint64, error) {
	output, err := runZFSQuery(ctx, 3*time.Second, target.tool, "create", "-nP",
		"-b", strconv.Itoa(vmVolumeBlockSize), "-V", strconv.FormatUint(bytes, 10), target.name+"-policy-probe")
	if err != nil {
		return 0, ErrZFSUnavailable
	}
	var reservation uint64
	for line := range strings.SplitSeq(string(output), "\n") {
		raw, found := strings.CutPrefix(line, "property\trefreservation\t")
		if !found {
			continue
		}
		n, parseErr := strconv.ParseUint(raw, 10, 64)
		if reservation != 0 || parseErr != nil || n < bytes {
			return 0, ErrZFSUnavailable
		}
		reservation = n
	}
	if reservation == 0 {
		return 0, ErrZFSUnavailable
	}
	return reservation, nil
}

func (target vmVolumeTarget) refreservation(ctx context.Context) (uint64, error) {
	output, err := runZFSQuery(ctx, 3*time.Second, target.tool, "get", "-Hp", "-o", "value", "refreservation", target.name)
	if err != nil {
		return 0, ErrZFSUnavailable
	}
	value := strings.TrimSpace(string(output))
	if value == "none" {
		return 0, nil
	}
	reservation, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return 0, ErrZFSUnavailable
	}
	return reservation, nil
}

func (target vmVolumeTarget) setRefreservation(ctx context.Context, bytes uint64) error {
	_, setErr := runZFSQuery(ctx, 10*time.Second, target.tool, "set", "refreservation="+strconv.FormatUint(bytes, 10), target.name)
	seen, readErr := target.refreservation(ctx)
	if readErr != nil || target.checkPool(ctx) != nil {
		return ErrZFSUnconfirmed
	}
	if seen == bytes {
		return nil
	}
	var failure *exec.ExitError
	if errors.As(setErr, &failure) && strings.Contains(string(failure.Stderr), "out of space") {
		return ErrVMVolumeCapacity
	}
	return ErrZFSUnconfirmed
}
