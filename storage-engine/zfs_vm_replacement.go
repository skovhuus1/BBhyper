package storage

import (
	"context"
	"errors"
	"strings"
	"time"
)

func vmReplacementTargets(ctx context.Context, id, pool string) (active, staged, retired vmVolumeTarget, err error) {
	active, err = findVMVolumeTarget(ctx, pool, id)
	if err != nil {
		return
	}
	staged, retired = active, active
	staged.name = active.pool.Name + "/bbhyper-restore-stage-" + id
	retired.name = active.pool.Name + "/bbhyper-restore-retired-" + id
	if !zfsDatasetName.MatchString(staged.name) || !zfsDatasetName.MatchString(retired.name) {
		err = ErrZFSChangeBlocked
	}
	return
}

func (target vmVolumeTarget) readReplacement(ctx context.Context, guid, identity string) (VMVolume, error) {
	volume, err := target.read(ctx, guid)
	if err == nil && (volume.RestoreIdentity != identity || volume.ReadOnly) {
		return VMVolume{}, ErrVMVolumeChanged
	}
	return volume, err
}

// PrepareVMReplacementVolume reserves a volume outside the name the VM can
// boot. The caller serializes replacement operations and has no cutover journal.
func PrepareVMReplacementVolume(ctx context.Context, id string, original VMVolumeRef, bytes uint64, identity string,
	constraints *VMStorageConstraints,
) (VMVolume, error) {
	if !original.Valid() || !ValidVMVolumeSize(bytes) || !validVMRestoreIdentity(identity) || (constraints != nil && !constraints.Valid()) {
		return VMVolume{}, ErrZFSChangeBlocked
	}
	active, staged, retired, err := vmReplacementTargets(ctx, id, original.PoolGUID)
	if err != nil {
		return VMVolume{}, err
	}
	if _, err := active.read(ctx, original.VolumeGUID); err != nil {
		return VMVolume{}, err
	}
	if _, err := retired.read(ctx, ""); !errors.Is(err, ErrVMVolumeNotFound) {
		return VMVolume{}, errors.Join(ErrVMVolumeChanged, err)
	}
	switch existing, err := staged.read(ctx, ""); {
	case errors.Is(err, ErrVMVolumeNotFound):
	case err != nil:
		return VMVolume{}, err
	case existing.RestoreIdentity == "":
		return VMVolume{}, ErrVMVolumeChanged
	case existing.RestoreIdentity != identity:
		if err := staged.destroy(ctx, existing.Ref.VolumeGUID); err != nil {
			return VMVolume{}, err
		}
	}
	return staged.create(ctx, bytes, constraints, identity)
}

func DiscardVMReplacementVolume(ctx context.Context, id string, ref VMVolumeRef, identity string) error {
	_, staged, _, err := vmReplacementTargets(ctx, id, ref.PoolGUID)
	if err != nil {
		return err
	}
	if _, err := staged.readReplacement(ctx, ref.VolumeGUID, identity); err != nil {
		if errors.Is(err, ErrVMVolumeNotFound) {
			return nil
		}
		return err
	}
	return staged.destroy(ctx, ref.VolumeGUID)
}

// PublishVMReplacementVolume recovers both rename boundaries by GUID. Once
// the VM definition is committed, the retired volume may already be gone.
func PublishVMReplacementVolume(ctx context.Context, id string, before, after VMVolumeRef, identity string, committed bool) error {
	if !before.Valid() || !after.Valid() || before.PoolGUID != after.PoolGUID || before == after || !validVMRestoreIdentity(identity) {
		return ErrVMVolumeChanged
	}
	active, staged, retired, err := vmReplacementTargets(ctx, id, before.PoolGUID)
	if err != nil {
		return err
	}
	current, activeErr := active.read(ctx, "")
	old, retiredErr := retired.read(ctx, before.VolumeGUID)
	if retiredErr != nil && !errors.Is(retiredErr, ErrVMVolumeNotFound) {
		return retiredErr
	}
	if activeErr == nil && current.Ref == after && current.RestoreIdentity == identity && !current.ReadOnly {
		if old.Ref == before || (committed && errors.Is(retiredErr, ErrVMVolumeNotFound)) {
			return nil
		}
		return ErrVMVolumeChanged
	}
	if committed {
		return ErrVMVolumeChanged
	}
	if _, err := staged.readReplacement(ctx, after.VolumeGUID, identity); err != nil {
		return err
	}
	switch {
	case activeErr == nil && current.Ref == before && errors.Is(retiredErr, ErrVMVolumeNotFound):
		if err := CheckVMVolumeDeletion(ctx, id, before, current.SizeBytes); err != nil {
			return err
		}
		if err := renameVMReplacementVolume(ctx, active, retired, before.VolumeGUID); err != nil {
			return err
		}
	case errors.Is(activeErr, ErrVMVolumeNotFound) && old.Ref == before:
	default:
		return errors.Join(ErrVMVolumeChanged, activeErr)
	}
	if err := renameVMReplacementVolume(ctx, staged, active, after.VolumeGUID); err != nil {
		return err
	}
	_, err = active.readReplacement(ctx, after.VolumeGUID, identity)
	return err
}

func renameVMReplacementVolume(ctx context.Context, source, destination vmVolumeTarget, guid string) error {
	if _, err := source.read(ctx, guid); err != nil {
		return err
	}
	if _, err := destination.read(ctx, ""); !errors.Is(err, ErrVMVolumeNotFound) {
		return errors.Join(ErrVMVolumeChanged, err)
	}
	output, ran := runZFSQuery(ctx, 30*time.Second, source.tool, "rename", source.name, destination.name)
	if _, err := destination.read(ctx, guid); err != nil {
		return errors.Join(ErrZFSUnconfirmed, err, ran, errors.New(strings.TrimSpace(string(output))))
	}
	return nil
}

func ReleaseReplacedVMVolume(ctx context.Context, id string, before, after VMVolumeRef, identity string) error {
	if !before.Valid() || !after.Valid() || before.PoolGUID != after.PoolGUID || before == after || !validVMRestoreIdentity(identity) {
		return ErrVMVolumeChanged
	}
	active, _, retired, err := vmReplacementTargets(ctx, id, before.PoolGUID)
	if err != nil {
		return err
	}
	if _, err := active.readReplacement(ctx, after.VolumeGUID, identity); err != nil {
		return err
	}
	return retired.destroy(ctx, before.VolumeGUID)
}
