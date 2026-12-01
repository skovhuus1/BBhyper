package agent

import (
	"context"

	"virtualization-platform/container-engine"
)

func (l Linux) ContainerJob(ctx context.Context, id string, input container.JobInput) (container.JobStatus, error) {
	status, err := container.Dispatch(ctx, id, input)
	if err != nil {
		return status, VMError{Code: container.JobError(err)}
	}
	return status, nil
}

func (c *Client) ContainerJob(ctx context.Context, agentID, id string, input container.JobInput) (container.JobStatus, error) {
	if !ValidID(agentID) || !input.Valid(id) {
		return container.JobStatus{}, VMError{Code: "invalid_container"}
	}
	var status container.JobStatus
	if err := c.jsonOperation(ctx, agentID, "/v1/container-jobs/"+id, input, &status); err != nil {
		return container.JobStatus{}, err
	}
	if !status.Valid(input) {
		return container.JobStatus{}, ErrProtocol
	}
	return status, nil
}
