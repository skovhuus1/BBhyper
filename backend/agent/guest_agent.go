package agent

import (
	"context"
	"errors"
	"os"

	"virtualization-platform/compute-engine"
)

func (l Linux) VMGuestAgent(ctx context.Context, vm string, _ struct{}) (compute.GuestAgentReport, error) {
	retired, err := compute.DefinitionRetired(compute.DefinitionsDir, vm)
	if err != nil {
		return compute.GuestAgentReport{}, err
	}
	if retired {
		return compute.GuestAgentReport{}, VMError{"vm_not_found"}
	}
	definition, err := compute.Load(compute.DefinitionsDir, vm)
	if errors.Is(err, os.ErrNotExist) {
		return compute.GuestAgentReport{}, VMError{"vm_not_found"}
	}
	if err != nil {
		return compute.GuestAgentReport{}, err
	}
	return compute.ReadGuestAgent(ctx, definition)
}

func (c *Client) VMGuestAgent(ctx context.Context, agentID, vm string) (compute.GuestAgentReport, error) {
	if !ValidID(agentID) || !ValidID(vm) {
		return compute.GuestAgentReport{}, VMError{"vm_not_found"}
	}
	var result compute.GuestAgentReport
	err := c.jsonOperation(ctx, agentID, "/v1/vms/"+vm+"/guest-agent", struct{}{}, &result)
	if err == nil && !result.Valid(vm) {
		return compute.GuestAgentReport{}, ErrProtocol
	}
	return result, err
}
