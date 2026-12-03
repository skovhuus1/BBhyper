package agent

import (
	"context"
	"errors"

	"virtualization-platform/storage-engine"
)

func (l Linux) ChangeMultipathPath(ctx context.Context, _ string, change storage.MultipathPathChange) (storage.MultipathPathResult, error) {
	result, err := storage.ChangeMultipathPath(ctx, change)
	switch {
	case err == nil:
		return result, nil
	case errors.Is(err, storage.ErrMultipathChanged):
		return result, VMError{Code: "multipath_path_changed"}
	case errors.Is(err, storage.ErrMultipathLastPath):
		return result, VMError{Code: "multipath_last_path"}
	case errors.Is(err, storage.ErrMultipathPathOffline):
		return result, VMError{Code: "multipath_path_offline"}
	case errors.Is(err, storage.ErrMultipathUnavailable):
		return result, VMError{Code: "multipath_unavailable"}
	default:
		return result, VMError{Code: "multipath_unconfirmed"}
	}
}

func (c *Client) ChangeMultipathPath(ctx context.Context, agentID, id string, change storage.MultipathPathChange) (storage.MultipathPathResult, error) {
	var result storage.MultipathPathResult
	if !ValidID(agentID) || !ValidID(id) || !change.Valid() {
		return result, VMError{Code: "invalid_multipath_change"}
	}
	if err := c.jsonOperation(ctx, agentID, "/v1/storage/"+id+"/multipath-path", change, &result); err != nil {
		return result, err
	}
	if !result.Matches(change) {
		return storage.MultipathPathResult{}, ErrProtocol
	}
	return result, nil
}
