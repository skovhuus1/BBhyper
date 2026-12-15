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

func (l Linux) Docker(ctx context.Context, id string, r compute.DockerRequest) (compute.DockerResult, error) {
	if !ValidID(id) || !r.Valid() {
		return compute.DockerResult{}, VMError{"invalid_docker_request"}
	}
	retired, err := compute.DefinitionRetired(compute.DefinitionsDir, id)
	if err != nil || retired {
		return compute.DockerResult{}, VMError{"vm_not_found"}
	}
	vm, err := compute.Load(compute.DefinitionsDir, id)
	if err != nil || !vm.CloudInit.Docker {
		return compute.DockerResult{}, VMError{"vm_not_found"}
	}
	return compute.ManageDocker(ctx, vm, r)
}

func (c *Client) Docker(ctx context.Context, agentID, vm string, r compute.DockerRequest) (compute.DockerResult, error) {
	var result compute.DockerResult
	if !ValidID(agentID) || !ValidID(vm) || !r.Valid() {
		return result, ErrProtocol
	}
	err := c.jsonOperationLimit(ctx, agentID, "/v1/vms/"+vm+"/docker", r, &result, 5<<20)
	return result, err
}
