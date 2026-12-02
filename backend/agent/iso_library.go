package agent

import (
	"context"
	"errors"

	"virtualization-platform/compute-engine"
)

func (l Linux) BrowseISO(ctx context.Context, _ string, request compute.ISOLibraryRequest) (compute.ISOLibraryResult, error) {
	result, err := compute.BrowseISO(ctx, request)
	return result, isoLibraryError(err)
}

func isoLibraryError(err error) error {
	switch {
	case errors.Is(err, compute.ErrISOSelection):
		return VMError{"iso_library_invalid"}
	case errors.Is(err, compute.ErrISOStore):
		return VMError{"iso_store_unavailable"}
	case errors.Is(err, compute.ErrISOFile):
		return VMError{"vm_iso_missing"}
	case errors.Is(err, compute.ErrISORevision):
		return VMError{"vm_iso_changed"}
	case errors.Is(err, compute.ErrISOFileFormat):
		return VMError{"vm_iso_format"}
	default:
		return err
	}
}

func (c *Client) BrowseISO(ctx context.Context, agentID string, request compute.ISOLibraryRequest) (compute.ISOLibraryResult, error) {
	if !ValidID(agentID) || !request.Valid() {
		return compute.ISOLibraryResult{}, VMError{"iso_library_invalid"}
	}
	var result compute.ISOLibraryResult
	err := c.jsonOperationLimit(ctx, agentID, "/v1/iso-library/"+agentID, request, &result, 2*1024*1024)
	if err == nil && !result.Valid(request) {
		return compute.ISOLibraryResult{}, ErrProtocol
	}
	return result, err
}
