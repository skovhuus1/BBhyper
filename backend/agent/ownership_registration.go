package agent

import (
	"context"
	"errors"
	"net/http"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
)

const ownershipRegistrationPath = "/v1/vm-ownership/"

func registerVMOwnershipProtection(mux *http.ServeMux, agentID string,
	protect func(context.Context, compute.VMOwnershipRegistration) error,
) {
	mux.HandleFunc("PUT "+ownershipRegistrationPath+"{id}", operationHandler(agentID, make(chan struct{}, 2), "invalid_vm_ownership_registration",
		func(ctx context.Context, _ string, request compute.VMOwnershipRegistration) (compute.VMOwnershipRegistration, error) {
			return request, ownershipRegistrationFailure(protect(ctx, request))
		},
		func(id string, request compute.VMOwnershipRegistration) bool {
			return request.Valid() && request.Claim.VM.ID == id && request.Claim.Owner.NodeID == agentID
		}))
}

func ownershipRegistrationFailure(err error) error {
	switch {
	case errors.Is(err, compute.ErrFailoverDefinition):
		return VMError{Code: "vm_revision_changed"}
	case errors.Is(err, compute.ErrLiveMigrationDestinationBusy):
		return VMError{Code: "vm_ownership_requires_stopped"}
	case errors.Is(err, compute.ErrFailoverStorage), errors.Is(err, compute.ErrVMStateLayout):
		return VMError{Code: "vm_ownership_storage_unavailable"}
	case errors.Is(err, compute.ErrFailoverState), errors.Is(err, compute.ErrVMRetired):
		return VMError{Code: "vm_ownership_unsupported"}
	case errors.Is(err, cluster.ErrOwnershipConflict), errors.Is(err, compute.ErrVMOwnership):
		return VMError{Code: "vm_ownership_conflict"}
	case errors.Is(err, cluster.ErrLiveMigrationSourceBootUnconfirmed):
		return VMError{Code: "vm_ownership_boot_unconfirmed"}
	default:
		return err
	}
}

func (c *Client) ProtectVMOwnership(ctx context.Context, agentID string, request compute.VMOwnershipRegistration) error {
	if !request.Valid() || request.Claim.Owner.NodeID != agentID {
		return ErrProtocol
	}
	var response compute.VMOwnershipRegistration
	if err := c.jsonOperation(ctx, agentID, ownershipRegistrationPath+request.Claim.VM.ID, request, &response); err != nil {
		var remote *HTTPError
		if errors.As(err, &remote) && remote.Status == http.StatusNotFound {
			return VMError{Code: "vm_ownership_unsupported"}
		}
		return err
	}
	if response != request {
		return ErrProtocol
	}
	return nil
}
