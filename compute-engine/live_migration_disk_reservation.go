package compute

import (
	"errors"

	"virtualization-platform/storage-engine"
)

var ErrLiveMigrationDiskReservation = errors.New("the destination could not confirm the migration disk reservation")

// LiveMigrationDiskTarget describes the checked source plus the selected pool
// and its placement constraints. Source volume identity and size are taken
// from the definition bound to the handoff's revision.
type LiveMigrationDiskTarget struct {
	Target      LiveMigrationTarget          `json:"target"`
	PoolGUID    string                       `json:"poolGuid"`
	Constraints storage.VMStorageConstraints `json:"constraints"`
}

func (input LiveMigrationDiskTarget) Valid() bool {
	source := input.Target.Definition
	required := source.StoragePolicy.Constraints
	return input.Target.Valid() && input.Target.Disk == (LiveMigrationDiskReservation{}) &&
		input.Target.CPU.Valid() && source.ZFSVolume.Valid() &&
		input.Target.Definition.SystemDiskBytes() != 0 && storage.ValidZFSGUID(input.PoolGUID) &&
		input.PoolGUID != source.ZFSVolume.PoolGUID && input.Constraints.Valid() &&
		input.Constraints.VdevFailures >= required.VdevFailures &&
		input.Constraints.MinimumFreeGiB >= required.MinimumFreeGiB &&
		(required.Media != storage.VMStorageSolidState || input.Constraints.Media == storage.VMStorageSolidState)
}

type LiveMigrationDiskReservation struct {
	Preparation LiveMigrationPreparation `json:"preparation"`
	Source      storage.VMVolumeRef      `json:"source"`
	Destination storage.VMVolumeRef      `json:"destination"`
	SizeBytes   uint64                   `json:"sizeBytes"`
}

func (receipt LiveMigrationDiskReservation) ValidFor(input LiveMigrationDiskTarget) bool {
	return input.Valid() && receipt.Destination.PoolGUID == input.PoolGUID && receipt.matchesTarget(input.Target)
}

func (receipt LiveMigrationDiskReservation) matchesTarget(target LiveMigrationTarget) bool {
	return receipt.Preparation == target.Preparation && receipt.Source == target.Definition.ZFSVolume &&
		receipt.Source.Valid() && receipt.Destination.Valid() && receipt.Destination.PoolGUID != receipt.Source.PoolGUID &&
		receipt.Destination.VolumeGUID != receipt.Source.VolumeGUID && receipt.SizeBytes == target.Definition.SystemDiskBytes()
}
