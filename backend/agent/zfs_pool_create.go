package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"virtualization-platform/storage-engine"
)

const zfsPoolCreateDir = "/var/lib/bbhyper/zfs-pool-creates"

type zfsPoolCreateRecord struct {
	Revision string                  `json:"revision"`
	Result   *storage.ZFSPoolCreated `json:"result,omitempty"`
	Error    string                  `json:"error,omitempty"`
}

func (l Linux) ReadZFSPoolCandidates(ctx context.Context, _ string, _ struct{}) (storage.ZFSPoolCandidates, error) {
	disks, err := storage.ReadZFSPoolCandidates(ctx)
	switch {
	case errors.Is(err, storage.ErrZFSPoolCreateUnsupported):
		return disks, VMError{"zfs_pool_create_unsupported"}
	case err != nil:
		return disks, VMError{"zfs_pool_disks_unavailable"}
	default:
		return disks, nil
	}
}

func (l Linux) CreateZFSPool(ctx context.Context, id string, plan storage.ZFSPoolCreatePlan) (storage.ZFSPoolCreated, error) {
	return createZFSPoolWithRecord(ctx, zfsPoolCreateDir, id, plan, storage.CreateZFSPool)
}

// Keep the plan and job ID through an interrupted native call. Storage only
// reissues the create after revalidating all original disk identities.
func createZFSPoolWithRecord(ctx context.Context, dir, id string, plan storage.ZFSPoolCreatePlan,
	apply func(context.Context, string, storage.ZFSPoolCreatePlan) (storage.ZFSPoolCreated, error),
) (storage.ZFSPoolCreated, error) {
	if !ValidID(id) || !plan.Valid() {
		return storage.ZFSPoolCreated{}, VMError{"invalid_zfs_pool_create"}
	}
	filename := filepath.Join(dir, id+".json")
	revision := plan.Revision()
	var record zfsPoolCreateRecord
	data, err := os.ReadFile(filename)
	replay := err == nil
	switch {
	case replay:
		if json.Unmarshal(data, &record) != nil || record.Revision == "" {
			return storage.ZFSPoolCreated{}, VMError{"zfs_pool_create_unconfirmed"}
		}
		if record.Revision != revision {
			return storage.ZFSPoolCreated{}, VMError{"zfs_pool_create_conflict"}
		}
		if record.Result != nil {
			if record.Result.Matches(plan) && record.Error == "" {
				return *record.Result, nil
			}
			return storage.ZFSPoolCreated{}, VMError{"zfs_pool_create_unconfirmed"}
		}
		if record.Error != "" {
			return storage.ZFSPoolCreated{}, VMError{record.Error}
		}
	case errors.Is(err, os.ErrNotExist):
		record.Revision = revision
		if err := saveOperationRecord(filename, record); err != nil {
			return storage.ZFSPoolCreated{}, VMError{"zfs_pool_create_unconfirmed"}
		}
	default:
		return storage.ZFSPoolCreated{}, VMError{"zfs_pool_create_unconfirmed"}
	}
	result, err := apply(ctx, id, plan)
	switch {
	case err == nil && result.Matches(plan):
		record.Result = &result
	case errors.Is(err, storage.ErrZFSPoolNameInUse):
		record.Error = "zfs_pool_name_in_use"
	case !replay && errors.Is(err, storage.ErrZFSPoolDiskChanged):
		record.Error = "zfs_pool_disk_changed"
	case !replay && errors.Is(err, storage.ErrZFSPoolCreateUnsupported):
		record.Error = "zfs_pool_create_unsupported"
	default:
		return storage.ZFSPoolCreated{}, VMError{"zfs_pool_create_unconfirmed"}
	}
	if err := saveOperationRecord(filename, record); err != nil {
		return storage.ZFSPoolCreated{}, VMError{"zfs_pool_create_unconfirmed"}
	}
	if record.Error != "" {
		return storage.ZFSPoolCreated{}, VMError{record.Error}
	}
	return result, nil
}

func (c *Client) ReadZFSPoolCandidates(ctx context.Context, agentID string) (storage.ZFSPoolCandidates, error) {
	if !ValidID(agentID) {
		return storage.ZFSPoolCandidates{}, VMError{"invalid_zfs_pool_create"}
	}
	var result storage.ZFSPoolCandidates
	if err := c.jsonOperationLimit(ctx, agentID, "/v1/storage/"+agentID+"/zfs-pool-candidates",
		struct{}{}, &result, 4*1024*1024); err != nil {
		return storage.ZFSPoolCandidates{}, err
	}
	if !result.Valid() {
		return storage.ZFSPoolCandidates{}, ErrProtocol
	}
	return result, nil
}

func (c *Client) CreateZFSPool(ctx context.Context, agentID, id string, plan storage.ZFSPoolCreatePlan) (storage.ZFSPoolCreated, error) {
	if !ValidID(agentID) || !ValidID(id) || !plan.Valid() {
		return storage.ZFSPoolCreated{}, VMError{"invalid_zfs_pool_create"}
	}
	var result storage.ZFSPoolCreated
	if err := c.jsonOperation(ctx, agentID, "/v1/storage/"+id+"/zfs-pool-create", plan, &result); err != nil {
		return storage.ZFSPoolCreated{}, err
	}
	if !result.Matches(plan) {
		return storage.ZFSPoolCreated{}, ErrProtocol
	}
	return result, nil
}
