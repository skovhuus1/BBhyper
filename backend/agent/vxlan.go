package agent

import (
	"context"
	"errors"
	"os"

	"virtualization-platform/network-engine"
)

type VXLANChange struct {
	VLAN    uint16         `json:"vlan"`
	Desired *network.VXLAN `json:"desired"`
}

func (c VXLANChange) Valid() bool {
	return c.VLAN > 1 && c.VLAN <= network.MaxVLAN && (c.Desired == nil || c.Desired.Valid())
}

type VXLANOperations struct {
	Preview func(context.Context, string, VXLANChange) (network.VXLANPreview, error)
	Apply   func(context.Context, string, network.VXLANPlan) (network.VXLANPlan, error)
	Inspect func(context.Context, string, VXLANStatusRequest) (network.VXLANObservation, error)
}

type VXLANStatusRequest struct {
	VLAN uint16 `json:"vlan"`
}

func (request VXLANStatusRequest) Valid() bool {
	return request.VLAN > 1 && request.VLAN <= network.MaxVLAN
}

func (l Linux) InspectVXLAN(ctx context.Context, _ string, request VXLANStatusRequest) (network.VXLANObservation, error) {
	return network.InspectVXLAN(ctx, request.VLAN)
}

func (l Linux) PlanVXLAN(ctx context.Context, _ string, change VXLANChange) (network.VXLANPreview, error) {
	if !directoryWritable(network.GroupsDir) || !network.Available(ctx) {
		return network.VXLANPreview{}, VMError{"vm_network_unavailable"}
	}
	result, err := network.PreviewVXLAN(ctx, change.VLAN, change.Desired)
	if errors.Is(err, network.ErrVXLANRejected) || errors.Is(err, os.ErrNotExist) {
		return network.VXLANPreview{}, VMError{"vxlan_change_rejected"}
	}
	return result, err
}

func (l Linux) ApplyVXLAN(ctx context.Context, _ string, plan network.VXLANPlan) (network.VXLANPlan, error) {
	if !directoryWritable(network.GroupsDir) || !network.Available(ctx) {
		return network.VXLANPlan{}, VMError{"vm_network_unavailable"}
	}
	result, err := network.ApplyVXLAN(ctx, plan)
	if errors.Is(err, network.ErrVXLANRejected) {
		return network.VXLANPlan{}, VMError{"vxlan_change_rejected"}
	}
	return result, err
}

func (c *Client) PlanVXLAN(ctx context.Context, agentID, id string, change VXLANChange) (network.VXLANPreview, error) {
	if !ValidID(agentID) || !ValidID(id) || !change.Valid() {
		return network.VXLANPreview{}, VMError{"invalid_vxlan"}
	}
	var result network.VXLANPreview
	if err := c.jsonOperation(ctx, agentID, "/v1/network/vxlan/"+id+"/preview", change, &result); err != nil {
		return network.VXLANPreview{}, err
	}
	if !result.MatchesDesired(change.VLAN, change.Desired) || !result.ValidUnderlay() {
		return network.VXLANPreview{}, ErrProtocol
	}
	return result, nil
}

func (c *Client) ApplyVXLAN(ctx context.Context, agentID, id string, plan network.VXLANPlan) error {
	if !ValidID(agentID) || !ValidID(id) || !plan.Valid() {
		return VMError{"invalid_vxlan"}
	}
	var rollback network.VXLANPlan
	if err := c.jsonOperation(ctx, agentID, "/v1/network/vxlan/"+id, plan, &rollback); err != nil {
		return err
	}
	if !rollback.Equal(plan.Inverse()) {
		return ErrProtocol
	}
	return nil
}

func (c *Client) InspectVXLAN(ctx context.Context, agentID, id string, request VXLANStatusRequest) (network.VXLANObservation, error) {
	if !ValidID(agentID) || !ValidID(id) || !request.Valid() {
		return network.VXLANObservation{}, VMError{"invalid_vxlan"}
	}
	var result network.VXLANObservation
	if err := c.jsonOperation(ctx, agentID, "/v1/network/vxlan/"+id+"/status", request, &result); err != nil {
		return network.VXLANObservation{}, err
	}
	if !result.Valid() || result.VLAN != request.VLAN {
		return network.VXLANObservation{}, ErrProtocol
	}
	return result, nil
}
