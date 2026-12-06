package agent

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/update-engine"
)

const plannedVMRestartPath = "/v1/vm-ownership/"

func (l Linux) InspectPlannedVMRestart(ctx context.Context, id string, input PowerInput) (*cluster.PlannedVMRestart, error) {
	if !ValidID(id) || !input.Valid() || input.Action != compute.PowerStart {
		return nil, VMError{"invalid_vm_power"}
	}
	// Once the ordinary power action has a receipt, replay it rather than
	// granting new ownership again if the host has since rebooted.
	_, err := os.Lstat(filepath.Join(compute.DefinitionsDir, ".power", input.OperationID+".json"))
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return compute.InspectPlannedVMRestart(ctx, id, verifiedPlannedRestart)
}

func (l Linux) AdoptPlannedVMRestart(ctx context.Context, plan cluster.PlannedVMRestart) error {
	return compute.AdoptPlannedVMRestart(ctx, plan, verifiedPlannedRestart)
}

func verifiedPlannedRestart(previous, current cluster.NodeBoot) (string, error) {
	witness, err := update.ObserveGuestRestart(current.NodeID)
	if err != nil {
		return "", err
	}
	if witness == nil || !witness.Valid() || witness.NodeID != previous.NodeID ||
		witness.OldBootID != previous.BootID || witness.NewBootID != current.BootID {
		return "", compute.ErrPlannedVMRestartWitness
	}
	return witness.OperationID, nil
}

func registerPlannedVMRestart(mux *http.ServeMux, agentID string, slot chan struct{},
	inspect func(context.Context, string, PowerInput) (*cluster.PlannedVMRestart, error),
	adopt func(context.Context, cluster.PlannedVMRestart) error,
) {
	controller := func(handler http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !verifiedControllerTLS(r) {
				writeVM(w, http.StatusForbidden, VMError{"host_token"})
				return
			}
			handler(w, r)
		}
	}
	mux.HandleFunc("PUT "+plannedVMRestartPath+"{id}/restart-review", controller(operationHandler(agentID, slot, "invalid_vm_power",
		func(ctx context.Context, id string, input PowerInput) (*cluster.PlannedVMRestart, error) {
			plan, err := inspect(ctx, id, input)
			return plan, plannedVMRestartFailure(err)
		}, func(_ string, input PowerInput) bool { return input.Valid() && input.Action == compute.PowerStart })))
	mux.HandleFunc("PUT "+plannedVMRestartPath+"{id}/restart-adopt", controller(operationHandler(agentID, slot, "invalid_vm_power",
		func(ctx context.Context, _ string, plan cluster.PlannedVMRestart) (cluster.PlannedVMRestart, error) {
			return plan, plannedVMRestartFailure(adopt(ctx, plan))
		}, func(id string, plan cluster.PlannedVMRestart) bool {
			return validHostRestartPlan(agentID, id, plan)
		})))
}

func plannedVMRestartFailure(err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return VMError{"vm_not_found"}
	case errors.Is(err, compute.ErrPlannedVMRestartWitness):
		return VMError{"vm_ownership_previous_boot"}
	case errors.Is(err, compute.ErrVMStorageMoveInProgress):
		return VMError{"vm_storage_move_in_progress"}
	case errors.Is(err, cluster.ErrConsensusUnavailable), errors.Is(err, cluster.ErrOwnershipInHandoff):
		return VMError{"vm_restart_ownership_unconfirmed"}
	default:
		return ownershipRegistrationFailure(err)
	}
}

func validHostRestartPlan(agentID, vmID string, plan cluster.PlannedVMRestart) bool {
	return plan.Valid() && plan.Handoff.Previous.VM.ID == vmID && plan.Handoff.Destination.NodeID == agentID
}

func (c *Client) InspectPlannedVMRestart(ctx context.Context, agentID, vmID string, input PowerInput) (*cluster.PlannedVMRestart, error) {
	if !ValidID(agentID) || !ValidID(vmID) || !input.Valid() || input.Action != compute.PowerStart {
		return nil, ErrProtocol
	}
	var plan *cluster.PlannedVMRestart
	err := c.jsonOperation(ctx, agentID, plannedVMRestartPath+vmID+"/restart-review", input, &plan)
	if err != nil {
		var remote *HTTPError
		if errors.As(err, &remote) && remote.Status == http.StatusNotFound {
			return nil, nil // Older hosts still support the ordinary power action.
		}
		return nil, err
	}
	if plan != nil && !validHostRestartPlan(agentID, vmID, *plan) {
		return nil, ErrProtocol
	}
	return plan, nil
}

func (c *Client) AdoptPlannedVMRestart(ctx context.Context, agentID string, plan cluster.PlannedVMRestart) error {
	vmID := plan.Handoff.Previous.VM.ID
	if !validHostRestartPlan(agentID, vmID, plan) {
		return ErrProtocol
	}
	var receipt cluster.PlannedVMRestart
	if err := c.jsonOperation(ctx, agentID, plannedVMRestartPath+vmID+"/restart-adopt", plan, &receipt); err != nil {
		return err
	}
	if receipt != plan {
		return ErrProtocol
	}
	return nil
}
