package jobs

import (
	"context"
	"slices"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/compute-engine"
	"virtualization-platform/storage-engine"
)

// SelectLiveMigrationDisk chooses a pool for an already authorized host pair.
// The receiving host inspects the actual reservation requirement before the
// controller presents this plan for approval.
func SelectLiveMigrationDisk(ctx context.Context, tx pgx.Tx, organization, source, destination string,
	definition compute.Definition,
) (LiveMigrationDiskPlacement, string, error) {
	var placement LiveMigrationDiskPlacement
	sourcePools, err := vmStoragePools(ctx, tx, source, false)
	if err != nil {
		return placement, "", err
	}
	sourceGUID := definition.ZFSVolume.PoolGUID
	requirements, err := storageRequirementsForMove(ctx, tx, organization, definition.StoragePolicy, sourcePools, sourceGUID)
	if err != nil {
		return placement, "", err
	}
	targets, err := vmStoragePools(ctx, tx, destination, true)
	if err != nil {
		return placement, "", err
	}
	targets = slices.DeleteFunc(targets, func(pool storage.ZFSPool) bool { return pool.GUID == sourceGUID })
	pool, code := requirements.SelectPool(targets, "", definition.SystemDiskBytes())
	if code != "" {
		return placement, "", agent.VMError{Code: code}
	}
	return LiveMigrationDiskPlacement{PoolGUID: pool.GUID, Constraints: requirements.VMStorageConstraints}, pool.Name, nil
}
