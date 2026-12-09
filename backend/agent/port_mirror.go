package agent

import (
	"context"
	"errors"

	"virtualization-platform/network-engine"
)

type PortMirrorOperations struct {
	List    func(context.Context, string, struct{}) ([]network.PortMirrorPlan, error)
	Preview func(context.Context, string, network.PortMirror) (network.PortMirrorPlan, error)
	Apply   func(context.Context, string, network.PortMirrorPlan) (network.PortMirrorPlan, error)
	Stop    func(context.Context, string, struct{}) (struct{}, error)
}

func (l Linux) ListPortMirrors(ctx context.Context, _ string, _ struct{}) ([]network.PortMirrorPlan, error) {
	if err := portGroupHostReady(ctx); err != nil {
		return nil, err
	}
	return network.ListPortMirrors(ctx)
}

func (l Linux) PreviewPortMirror(ctx context.Context, _ string, requested network.PortMirror) (network.PortMirrorPlan, error) {
	if err := portGroupHostReady(ctx); err != nil {
		return network.PortMirrorPlan{}, err
	}
	plan, err := network.PreviewPortMirror(ctx, requested)
	return plan, portMirrorError(err)
}

func (l Linux) ApplyPortMirror(ctx context.Context, _ string, plan network.PortMirrorPlan) (network.PortMirrorPlan, error) {
	if err := portGroupHostReady(ctx); err != nil {
		return network.PortMirrorPlan{}, err
	}
	if err := network.ApplyPortMirror(ctx, plan); err != nil {
		return network.PortMirrorPlan{}, portMirrorError(err)
	}
	return plan, nil
}

func (l Linux) StopPortMirror(ctx context.Context, id string, _ struct{}) (struct{}, error) {
	if err := portGroupHostReady(ctx); err != nil {
		return struct{}{}, err
	}
	return struct{}{}, portMirrorError(network.StopPortMirror(ctx, id))
}

func portMirrorError(err error) error {
	switch {
	case errors.Is(err, network.ErrInvalidPortMirror):
		return VMError{Code: "invalid_port_mirror"}
	case errors.Is(err, network.ErrPortMirrorChanged):
		return VMError{Code: "port_mirror_changed"}
	case errors.Is(err, network.ErrPortMirrorConflict):
		return VMError{Code: "port_mirror_conflict"}
	case errors.Is(err, network.ErrPortMirrorPortUnavailable):
		return VMError{Code: "port_mirror_adapter_unavailable"}
	case errors.Is(err, network.ErrPortMirrorStopped):
		return VMError{Code: "port_mirror_stopped"}
	default:
		return err
	}
}

func (c *Client) ListPortMirrors(ctx context.Context, agentID string) ([]network.PortMirrorPlan, error) {
	if !ValidID(agentID) {
		return nil, VMError{Code: "invalid_port_mirror"}
	}
	var plans []network.PortMirrorPlan
	err := c.jsonOperationLimit(ctx, agentID, "/v1/network/mirrors/"+agentID+"/status", struct{}{}, &plans, 64<<10)
	if err != nil {
		return nil, err
	}
	if plans == nil {
		return nil, ErrProtocol
	}
	seen := make(map[string]bool, len(plans))
	for _, plan := range plans {
		if !plan.Valid() || seen[plan.ID] {
			return nil, ErrProtocol
		}
		seen[plan.ID] = true
	}
	return plans, nil
}

func (c *Client) PreviewPortMirror(ctx context.Context, agentID string, request network.PortMirror) (network.PortMirrorPlan, error) {
	if !ValidID(agentID) || !request.Valid() {
		return network.PortMirrorPlan{}, VMError{Code: "invalid_port_mirror"}
	}
	var plan network.PortMirrorPlan
	err := c.jsonOperationLimit(ctx, agentID, "/v1/network/mirrors/"+request.ID+"/preview", request, &plan, 4096)
	if err != nil {
		return network.PortMirrorPlan{}, err
	}
	if !plan.Valid() || plan.PortMirror != request {
		return network.PortMirrorPlan{}, ErrProtocol
	}
	return plan, nil
}

func (c *Client) ApplyPortMirror(ctx context.Context, agentID string, plan network.PortMirrorPlan) error {
	if !ValidID(agentID) || !plan.Valid() {
		return VMError{Code: "invalid_port_mirror"}
	}
	var actual network.PortMirrorPlan
	err := c.jsonOperationLimit(ctx, agentID, "/v1/network/mirrors/"+plan.ID, plan, &actual, 4096)
	if err != nil {
		return err
	}
	if actual != plan {
		return ErrProtocol
	}
	return nil
}

func (c *Client) StopPortMirror(ctx context.Context, agentID, id string) error {
	if !ValidID(agentID) || !ValidID(id) {
		return VMError{Code: "invalid_port_mirror"}
	}
	return c.jsonOperationLimit(ctx, agentID, "/v1/network/mirrors/"+id+"/stop", struct{}{}, &struct{}{}, 4096)
}
