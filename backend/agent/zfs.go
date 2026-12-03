package agent

import (
	"context"
	"errors"
	"time"

	"virtualization-platform/storage-engine"
)

type ZFSDatasetQuery struct {
	PoolGUID string `json:"poolGuid"`
}

func (l Linux) ReadZFSDatasets(ctx context.Context, _ string, query ZFSDatasetQuery) (storage.ZFSDatasetInventory, error) {
	result, err := storage.ReadZFSDatasets(ctx, query.PoolGUID)
	if errors.Is(err, storage.ErrZFSPoolNotFound) {
		return storage.ZFSDatasetInventory{}, VMError{"zfs_pool_not_found"}
	}
	if err != nil {
		return storage.ZFSDatasetInventory{}, VMError{"zfs_datasets_unavailable"}
	}
	return result, nil
}

func (c *Client) ReadZFSDatasets(ctx context.Context, agentID, poolGUID string) (storage.ZFSDatasetInventory, error) {
	if !ValidID(agentID) || !storage.ValidZFSGUID(poolGUID) {
		return storage.ZFSDatasetInventory{}, VMError{"invalid_zfs_pool"}
	}
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	var result storage.ZFSDatasetInventory
	if err := c.jsonOperationLimit(ctx, agentID, "/v1/storage/"+agentID+"/zfs-datasets",
		ZFSDatasetQuery{PoolGUID: poolGUID}, &result, 32*1024*1024); err != nil {
		return storage.ZFSDatasetInventory{}, err
	}
	if !result.Valid(poolGUID) {
		return storage.ZFSDatasetInventory{}, ErrProtocol
	}
	return result, nil
}

func (l Linux) ChangeZFSDataset(ctx context.Context, id string, input storage.ZFSChange) (storage.ZFSChangeResult, error) {
	result, err := storage.ApplyZFSChange(ctx, id, input)
	switch {
	case err == nil:
		return result, nil
	case errors.Is(err, storage.ErrZFSPoolNotFound):
		return result, VMError{"zfs_pool_not_found"}
	case errors.Is(err, storage.ErrZFSDatasetChanged):
		return result, VMError{"zfs_dataset_changed"}
	case errors.Is(err, storage.ErrZFSChangeBlocked):
		return result, VMError{"zfs_change_unsupported"}
	case errors.Is(err, storage.ErrZFSSnapshotExists):
		return result, VMError{"zfs_snapshot_exists"}
	default:
		return result, VMError{"zfs_change_unconfirmed"}
	}
}

func (c *Client) ChangeZFSDataset(ctx context.Context, agentID, id string, input storage.ZFSChange) (storage.ZFSChangeResult, error) {
	if !ValidID(agentID) || !ValidID(id) || !input.Valid() {
		return storage.ZFSChangeResult{}, VMError{"invalid_zfs_change"}
	}
	var result storage.ZFSChangeResult
	if err := c.jsonOperation(ctx, agentID, "/v1/storage/"+id+"/zfs-dataset-change", input, &result); err != nil {
		return storage.ZFSChangeResult{}, err
	}
	if !result.Matches(input) {
		return storage.ZFSChangeResult{}, ErrProtocol
	}
	return result, nil
}
