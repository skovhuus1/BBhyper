package storage

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"
)

const vmVolumeMigrationOwner = "org.bbhyper:vm-migration"

// IncomingVMVolume is a separate, operation-owned zvol on the receiver. Its
// dataset name cannot be looked up through the VM's ordinary storage path.
type IncomingVMVolume struct {
	VMID        string
	Operation   string
	PoolGUID    string
	SizeBytes   uint64
	Constraints VMStorageConstraints
}

func (disk IncomingVMVolume) target(ctx context.Context) (vmVolumeTarget, error) {
	if !operationID.MatchString(disk.Operation) || !validVMVolumeSize(disk.SizeBytes) || !disk.Constraints.Valid() {
		return vmVolumeTarget{}, ErrZFSChangeBlocked
	}
	target, err := findVMVolumeTarget(ctx, disk.PoolGUID, disk.VMID)
	if err != nil {
		return vmVolumeTarget{}, err
	}
	target.name = target.pool.Name + "/bbhyper-incoming-" + disk.Operation
	if !zfsDatasetName.MatchString(target.name) {
		return vmVolumeTarget{}, ErrZFSChangeBlocked
	}
	return target, nil
}

// CheckReservation checks both names and the native reservation overhead
// without allocating storage or changing the destination host.
func (disk IncomingVMVolume) CheckReservation(ctx context.Context) error {
	target, err := disk.target(ctx)
	if err != nil {
		return err
	}
	if err := disk.checkOrdinaryName(ctx, target); err != nil {
		return err
	}
	if _, err := target.read(ctx, ""); !errors.Is(err, ErrVMVolumeNotFound) {
		if err == nil {
			err = ErrVMVolumeChanged
		}
		return err
	}
	return disk.checkReservationCapacity(ctx, target)
}

func (disk IncomingVMVolume) checkOrdinaryName(ctx context.Context, target vmVolumeTarget) error {
	ordinary := target
	ordinary.name = target.pool.Name + "/bbhyper-vm-" + disk.VMID
	if _, err := ordinary.read(ctx, ""); !errors.Is(err, ErrVMVolumeNotFound) {
		if err == nil {
			err = ErrVMVolumeChanged
		}
		return err
	}
	return nil
}

func (disk IncomingVMVolume) checkReservationCapacity(ctx context.Context, target vmVolumeTarget) error {
	reservation, err := target.plannedRefreservation(ctx, disk.SizeBytes)
	if err != nil {
		return err
	}
	if err := target.checkCurrentStoragePolicy(ctx, disk.Constraints, reservation); err != nil {
		return err
	}
	return target.checkPool(ctx)
}

// Adopt moves a received volume to the VM's ordinary dataset path on the
// same pool. The caller must hold the VM definition lock and confirm source
// fencing and the completion of the disk transfer before calling it.
func (disk IncomingVMVolume) Adopt(ctx context.Context, expectedGUID string) (VMVolume, error) {
	if !ValidZFSGUID(expectedGUID) {
		return VMVolume{}, ErrVMVolumeChanged
	}
	staged, err := disk.target(ctx)
	if err != nil {
		return VMVolume{}, err
	}
	ordinary := staged
	ordinary.name = staged.pool.Name + "/bbhyper-vm-" + disk.VMID
	current, err := disk.read(ctx, ordinary, expectedGUID)
	if errors.Is(err, ErrVMVolumeNotFound) {
		if _, err := disk.read(ctx, staged, expectedGUID); err != nil {
			return VMVolume{}, err
		}
		if err := staged.checkPool(ctx); err != nil {
			return VMVolume{}, err
		}
		_, renameErr := runZFSQuery(ctx, 10*time.Second, staged.tool, "rename", staged.name, ordinary.name)
		current, err = disk.read(ctx, ordinary, expectedGUID)
		if errors.Is(err, ErrVMVolumeNotFound) {
			return VMVolume{}, errors.Join(ErrZFSUnconfirmed, renameErr)
		}
	}
	if err != nil {
		return VMVolume{}, err
	}
	// A replay is valid only when the exact, tagged volume is at the new
	// path and the incoming path is gone. A replacement is left untouched.
	if _, err := staged.read(ctx, ""); !errors.Is(err, ErrVMVolumeNotFound) {
		if err == nil {
			err = ErrVMVolumeChanged
		}
		return VMVolume{}, err
	}
	return current, nil
}

// Reserve creates the operation's empty zvol. Replays before the first receipt
// can recover a matching zvol. Once recorded, the exact GUID is required.
// The caller holds the VM definition lock and keeps a durable copy of this plan.
func (disk IncomingVMVolume) Reserve(ctx context.Context, expectedGUID string) (VMVolume, error) {
	if expectedGUID != "" && !ValidZFSGUID(expectedGUID) {
		return VMVolume{}, ErrVMVolumeChanged
	}
	target, err := disk.target(ctx)
	if err != nil {
		return VMVolume{}, err
	}
	if err := disk.checkOrdinaryName(ctx, target); err != nil {
		return VMVolume{}, err
	}
	volume, err := disk.read(ctx, target, expectedGUID)
	if err == nil {
		return volume, target.checkCurrentStoragePolicy(ctx, disk.Constraints, 0)
	}
	if expectedGUID != "" || !errors.Is(err, ErrVMVolumeNotFound) {
		return volume, err
	}
	if err := disk.checkReservationCapacity(ctx, target); err != nil {
		return VMVolume{}, err
	}
	createErr := target.create(ctx, disk.SizeBytes, vmVolumeMigrationOwner+"="+disk.Operation)
	volume, err = disk.read(ctx, target, "")
	if errors.Is(err, ErrVMVolumeNotFound) {
		var failure *exec.ExitError
		if errors.As(createErr, &failure) && strings.Contains(string(failure.Stderr), "out of space") {
			return VMVolume{}, ErrVMVolumeCapacity
		}
		return VMVolume{}, errors.Join(ErrZFSUnconfirmed, createErr)
	}
	if err != nil {
		return VMVolume{}, err
	}
	return volume, target.checkCurrentStoragePolicy(ctx, disk.Constraints, 0)
}

// Discard removes only the zvol assigned to this operation. The caller has
// verified that the waiting QEMU or any other writer has stopped.
func (disk IncomingVMVolume) Discard(ctx context.Context, expectedGUID string) error {
	if expectedGUID != "" && !ValidZFSGUID(expectedGUID) {
		return ErrVMVolumeChanged
	}
	target, err := disk.target(ctx)
	if err != nil {
		return err
	}
	volume, err := disk.read(ctx, target, expectedGUID)
	if errors.Is(err, ErrVMVolumeNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return target.destroy(ctx, volume.Ref.VolumeGUID)
}

func (disk IncomingVMVolume) read(ctx context.Context, target vmVolumeTarget, expectedGUID string) (VMVolume, error) {
	volume, err := target.read(ctx, expectedGUID)
	if err != nil {
		return VMVolume{}, err
	}
	owner, err := target.moveProperty(ctx, vmVolumeMigrationOwner, target.name)
	if err != nil {
		return VMVolume{}, err
	}
	if owner != disk.Operation || volume.ReadOnly || volume.SizeBytes != disk.SizeBytes {
		return VMVolume{}, ErrVMVolumeChanged
	}
	return volume, nil
}
