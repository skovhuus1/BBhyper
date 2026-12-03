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
