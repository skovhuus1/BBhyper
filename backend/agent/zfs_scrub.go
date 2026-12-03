package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"virtualization-platform/storage-engine"
)

const zfsScrubDir = "/var/lib/bbhyper/zfs-scrubs"

type ZFSScrubRun struct {
	PoolGUID string                  `json:"poolGuid"`
	Status   *storage.ZFSScrubStatus `json:"status,omitempty"`
}

func (r ZFSScrubRun) Valid(guid string) bool {
	if !storage.ValidZFSGUID(guid) || r.PoolGUID != guid {
		return false
	}
	if r.Status == nil {
		return true
	}
	switch r.Status.State {
	case "running", "paused", "completed", "canceled":
		return r.Status.Valid(guid)
	default:
		return false
	}
}

type zfsScrubReceipt struct {
	PoolGUID  string                  `json:"poolGuid"`
	From      time.Time               `json:"from"`
	Until     time.Time               `json:"until"`
	StartedAt *time.Time              `json:"startedAt,omitempty"`
	Final     *storage.ZFSScrubStatus `json:"final,omitempty"`
	Blocked   bool                    `json:"blocked,omitempty"`
}

func (l Linux) ReadZFSScrub(ctx context.Context, _ string, query ZFSPoolQuery) (storage.ZFSScrubStatus, error) {
	status, err := storage.ReadZFSScrubStatus(ctx, query.PoolGUID)
	switch {
	case errors.Is(err, storage.ErrZFSPoolNotFound):
		return status, VMError{"zfs_pool_not_found"}
	case err != nil:
		return status, VMError{"zfs_scrub_unavailable"}
	default:
		return status, nil
	}
}

func (l Linux) ScrubZFS(ctx context.Context, id string, query ZFSPoolQuery) (ZFSScrubRun, error) {
	return scrubWithReceipt(ctx, zfsScrubDir, id, query.PoolGUID, storage.ReadZFSScrubStatus, storage.StartZFSScrub)
}

// The agent serializes scrub requests. A receipt is written before the first
// command, so polling or resuming only observes the already requested scan.
func scrubWithReceipt(ctx context.Context, dir, id, guid string,
	observe func(context.Context, string) (storage.ZFSScrubStatus, error),
	start func(context.Context, string) error,
) (ZFSScrubRun, error) {
	if !ValidID(id) || !storage.ValidZFSGUID(guid) {
		return ZFSScrubRun{}, VMError{"invalid_zfs_pool"}
	}
	path := filepath.Join(dir, id+".json")
	result := ZFSScrubRun{PoolGUID: guid}
	var receipt zfsScrubReceipt
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		before, err := observe(ctx, guid)
		switch {
		case errors.Is(err, storage.ErrZFSPoolNotFound):
			return result, VMError{"zfs_pool_not_found"}
		case err != nil:
			return result, VMError{"zfs_scrub_unconfirmed"}
		case !before.CanStart:
			return result, VMError{"zfs_scrub_blocked"}
		}
		now := time.Now().UTC().Truncate(time.Second)
		// Native scan timestamps have second precision. Wait for a later second
		// before starting another scan on a pool that just finished.
		if before.FinishedAt != nil && !now.After(*before.FinishedAt) {
			return result, VMError{"host_busy"}
		}
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		receipt = zfsScrubReceipt{PoolGUID: guid, From: now, Until: now.Add(32 * time.Second)}
		if err := saveOperationRecord(path, receipt); err != nil {
			return result, VMError{"zfs_scrub_unconfirmed"}
		}
		err = start(ctx, guid)
		switch {
		case err == nil:
			return result, nil
		case errors.Is(err, storage.ErrZFSScrubBlocked):
			receipt.Blocked = true
			if err := saveOperationRecord(path, receipt); err != nil {
				return result, VMError{"zfs_scrub_unconfirmed"}
			}
			return result, VMError{"zfs_scrub_blocked"}
		default:
			return result, VMError{"zfs_scrub_unconfirmed"}
		}
	}
	if err != nil || json.Unmarshal(data, &receipt) != nil || receipt.From.IsZero() ||
		!receipt.Until.After(receipt.From) {
		return result, VMError{"zfs_scrub_unconfirmed"}
	}
	if receipt.PoolGUID != guid {
		return result, VMError{"zfs_scrub_conflict"}
	}
	if receipt.Blocked {
		return result, VMError{"zfs_scrub_blocked"}
	}
	if receipt.Final != nil {
		result.Status = receipt.Final
		if result.Valid(guid) && (receipt.Final.State == "completed" || receipt.Final.State == "canceled") {
			return result, nil
		}
		return ZFSScrubRun{}, VMError{"zfs_scrub_unconfirmed"}
	}
	status, err := observe(ctx, guid)
	if err != nil || !status.Valid(guid) {
		return result, VMError{"zfs_scrub_unconfirmed"}
	}
	if !receipt.matches(status) {
		if status.CanStart && time.Now().After(receipt.Until) {
			return result, VMError{"zfs_scrub_not_observed"}
		}
		return result, VMError{"zfs_scrub_unconfirmed"}
	}
	if receipt.StartedAt == nil || status.State == "completed" || status.State == "canceled" {
		if receipt.StartedAt == nil {
			receipt.StartedAt = status.StartedAt
		}
		if status.State == "completed" || status.State == "canceled" {
			receipt.Final = &status
		}
		if err := saveOperationRecord(path, receipt); err != nil {
			return result, VMError{"zfs_scrub_unconfirmed"}
		}
	}
	result.Status = &status
	return result, nil
}

func (r zfsScrubReceipt) matches(status storage.ZFSScrubStatus) bool {
	switch status.State {
	case "running", "paused", "completed":
		start := status.StartedAt
		return start != nil && !start.Before(r.From) && !start.After(r.Until) &&
			(r.StartedAt == nil || start.Equal(*r.StartedAt))
	case "canceled":
		return r.StartedAt != nil && status.FinishedAt != nil && !status.FinishedAt.Before(*r.StartedAt)
	default:
		return false
	}
}

func (c *Client) ReadZFSScrub(ctx context.Context, agentID, guid string) (storage.ZFSScrubStatus, error) {
	if !ValidID(agentID) || !storage.ValidZFSGUID(guid) {
		return storage.ZFSScrubStatus{}, VMError{"invalid_zfs_pool"}
	}
	var status storage.ZFSScrubStatus
	if err := c.jsonOperation(ctx, agentID, "/v1/storage/"+agentID+"/zfs-scrub-status",
		ZFSPoolQuery{PoolGUID: guid}, &status); err != nil {
		return storage.ZFSScrubStatus{}, err
	}
	if !status.Valid(guid) {
		return storage.ZFSScrubStatus{}, ErrProtocol
	}
	return status, nil
}

func (c *Client) ScrubZFS(ctx context.Context, agentID, id, guid string) (ZFSScrubRun, error) {
	if !ValidID(agentID) || !ValidID(id) || !storage.ValidZFSGUID(guid) {
		return ZFSScrubRun{}, VMError{"invalid_zfs_pool"}
	}
	var result ZFSScrubRun
	if err := c.jsonOperation(ctx, agentID, "/v1/storage/"+id+"/zfs-scrub",
		ZFSPoolQuery{PoolGUID: guid}, &result); err != nil {
		return ZFSScrubRun{}, err
	}
	if !result.Valid(guid) {
		return ZFSScrubRun{}, ErrProtocol
	}
	return result, nil
}
