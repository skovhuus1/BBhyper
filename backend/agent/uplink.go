package agent

import (
	"context"
	"errors"

	"virtualization-platform/network-engine"
)

type UplinkOperations struct {
	Read    func(context.Context, string, struct{}) ([]network.UplinkObservation, error)
	Preview func(context.Context, string, network.UplinkChange) (network.UplinkPlan, error)
	Apply   func(context.Context, string, network.UplinkPlan) (network.UplinkPlan, error)
}

func (l Linux) ReadGuestUplinks(ctx context.Context, _ string, _ struct{}) ([]network.UplinkObservation, error) {
	if err := portGroupHostReady(ctx); err != nil {
		return nil, err
	}
	return network.GuestUplinks(ctx)
}

func (l Linux) PlanGuestUplink(ctx context.Context, id string, change network.UplinkChange) (network.UplinkPlan, error) {
	if err := portGroupHostReady(ctx); err != nil {
		return network.UplinkPlan{}, err
	}
	plan, err := network.PreviewUplink(ctx, id, change)
	return plan, guestUplinkError(err)
}

func (l Linux) ApplyGuestUplink(ctx context.Context, id string, plan network.UplinkPlan) (network.UplinkPlan, error) {
	if err := portGroupHostReady(ctx); err != nil {
		return network.UplinkPlan{}, err
	}
	if err := network.ApplyUplink(ctx, id, plan); err != nil {
		return network.UplinkPlan{}, guestUplinkError(err)
	}
	return plan, nil
}

func guestUplinkError(err error) error {
	switch {
	case errors.Is(err, network.ErrUplinkUnconfirmed):
		return VMError{Code: "uplink_unconfirmed"}
	case errors.Is(err, network.ErrUplinkProtected):
		return VMError{Code: "uplink_protected"}
	case errors.Is(err, network.ErrUplinkChanged):
		return VMError{Code: "uplink_changed"}
	case errors.Is(err, network.ErrUplinkDefaultInUse):
		return VMError{Code: "uplink_default_in_use"}
	case errors.Is(err, network.ErrUplinkVLANInUse):
		return VMError{Code: "uplink_vlan_in_use"}
	case errors.Is(err, network.ErrUplinkUnsupported):
		return VMError{Code: "uplink_unsupported"}
	default:
		return err
	}
}

func (c *Client) GuestUplinks(ctx context.Context, agentID, id string) ([]network.UplinkObservation, error) {
	if !ValidID(agentID) || !ValidID(id) {
		return nil, VMError{Code: "invalid_uplink"}
	}
	var result []network.UplinkObservation
	if err := c.jsonOperationLimit(ctx, agentID, "/v1/network/uplinks/"+id+"/status", struct{}{}, &result, 2<<20); err != nil {
		return nil, err
	}
	if result == nil || len(result) > 256 {
		return nil, ErrProtocol
	}
	seen := make(map[string]bool, len(result))
	for _, entry := range result {
		if !entry.Device.Valid() || seen[entry.Device.Interface] || (entry.Binding != nil && !entry.Binding.Valid()) ||
			(entry.Blocked != "" && entry.Blocked != "uplink_protected" && entry.Blocked != "uplink_unsupported") ||
			(entry.Duplex != "" && entry.Duplex != "full" && entry.Duplex != "half") ||
			(entry.Traffic != nil && entry.Traffic.SampledAtMillis <= 0) {
			return nil, ErrProtocol
		}
		seen[entry.Device.Interface] = true
	}
	return result, nil
}

func (c *Client) PlanGuestUplink(ctx context.Context, agentID, id string, change network.UplinkChange) (network.UplinkPlan, error) {
	if !ValidID(agentID) || !ValidID(id) || !change.Valid() {
		return network.UplinkPlan{}, VMError{Code: "invalid_uplink"}
	}
	var result network.UplinkPlan
	if err := c.jsonOperationLimit(ctx, agentID, "/v1/network/uplinks/"+id+"/preview", change, &result, 24<<10); err != nil {
		return network.UplinkPlan{}, err
	}
	if !result.Matches(id, change) {
		return network.UplinkPlan{}, ErrProtocol
	}
	return result, nil
}

func (c *Client) ApplyGuestUplink(ctx context.Context, agentID, id string, plan network.UplinkPlan) (network.UplinkPlan, error) {
	if !ValidID(agentID) || !ValidID(id) || !plan.Valid() || (plan.After != nil && plan.After.Operation != id) {
		return network.UplinkPlan{}, VMError{Code: "invalid_uplink"}
	}
	var result network.UplinkPlan
	if err := c.jsonOperationLimit(ctx, agentID, "/v1/network/uplinks/"+id, plan, &result, 24<<10); err != nil {
		return network.UplinkPlan{}, err
	}
	if !result.Equal(plan) {
		return network.UplinkPlan{}, ErrProtocol
	}
	return result, nil
}
