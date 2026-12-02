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
	case errors.Is(err, compute.ErrISOShare):
		return VMError{"iso_share_unavailable"}
	case errors.Is(err, compute.ErrISOContent):
		return VMError{"iso_share_mismatch"}
	default:
		return err
	}
}

func (l Linux) VerifyISOShare(ctx context.Context, _ string, request compute.ISOShareRequest) (compute.ISOShareResult, error) {
	result, err := compute.VerifySharedISO(ctx, request)
	return result, isoLibraryError(err)
}

func (c *Client) VerifyISOShare(ctx context.Context, agentID string, input compute.ISOShareRequest) (compute.ISOShareResult, error) {
	var result compute.ISOShareResult
	if !ValidID(agentID) || !input.Valid() {
		return result, VMError{"iso_library_invalid"}
	}
	request, err := c.operationRequest(ctx, agentID, "/v1/iso-shares/"+agentID, input)
	if err != nil {
		return result, err
	}
	client := c.longClient(compute.ISOShareTimeout)
	defer client.CloseIdleConnections()
	err = requestJSON(client, request, &result, 4096)
	if err == nil && !result.Valid(input) {
		return compute.ISOShareResult{}, ErrProtocol
	}
	return result, err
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
