package agent

import (
	"context"
	"errors"
	"os"

	"virtualization-platform/network-engine"
)

type PortGroupPlan struct {
	network.PortGroup
	Switch string `json:"switch"`
}

func (plan PortGroupPlan) Valid() bool {
	return plan.PortGroup.Valid() && plan.VLAN != 1 && plan.Switch == network.Switch
}

func (l Linux) PlanPortGroup(ctx context.Context, _ string, group network.PortGroup) (PortGroupPlan, error) {
	plan := PortGroupPlan{PortGroup: group, Switch: network.Switch}
	if !plan.Valid() {
		return PortGroupPlan{}, VMError{"invalid_port_group"}
	}
	if err := portGroupHostReady(ctx); err != nil {
		return PortGroupPlan{}, err
	}
	if _, err := network.Group(network.GroupsDir, group.VLAN); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return PortGroupPlan{}, err
		}
		return PortGroupPlan{}, VMError{"port_group_exists"}
	}
	return plan, nil
}

func (l Linux) CreatePortGroup(ctx context.Context, _ string, plan PortGroupPlan) (PortGroupPlan, error) {
	if !plan.Valid() {
		return PortGroupPlan{}, VMError{"invalid_port_group"}
	}
	if err := portGroupHostReady(ctx); err != nil {
		return PortGroupPlan{}, err
	}
	if err := network.Define(network.GroupsDir, plan.PortGroup); err == nil {
		return plan, nil
	} else if !errors.Is(err, os.ErrExist) {
		return PortGroupPlan{}, err
	}
	existing, err := network.Group(network.GroupsDir, plan.VLAN)
	if err != nil {
		return PortGroupPlan{}, err
	}
	if existing != plan.PortGroup {
		return PortGroupPlan{}, VMError{"port_group_exists"}
	}
	return plan, nil
}

func portGroupHostReady(ctx context.Context) error {
	if !directoryWritable(network.GroupsDir) || !network.Available(ctx) {
		return VMError{"vm_network_unavailable"}
	}
	if err := network.CheckExistingSwitch(ctx); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return VMError{"port_group_switch_conflict"}
	}
	return ctx.Err()
}

func (c *Client) PlanPortGroup(ctx context.Context, agentID, id string, group network.PortGroup) (PortGroupPlan, error) {
	plan := PortGroupPlan{PortGroup: group, Switch: network.Switch}
	return c.portGroupOperation(ctx, agentID, id, "/preview", group, plan)
}

func (c *Client) CreatePortGroup(ctx context.Context, agentID, id string, plan PortGroupPlan) (PortGroupPlan, error) {
	return c.portGroupOperation(ctx, agentID, id, "", plan, plan)
}

func (c *Client) portGroupOperation(ctx context.Context, agentID, id, suffix string, input any, expected PortGroupPlan) (PortGroupPlan, error) {
	if !ValidID(agentID) || !ValidID(id) || !expected.Valid() {
		return PortGroupPlan{}, VMError{"invalid_port_group"}
	}
	var result PortGroupPlan
	if err := c.jsonOperation(ctx, agentID, "/v1/network/port-groups/"+id+suffix, input, &result); err != nil {
		var response *HTTPError
		if errors.As(err, &response) && response.Status == 404 {
			return PortGroupPlan{}, VMError{"vm_network_unavailable"}
		}
		return PortGroupPlan{}, err
	}
	if result != expected {
		return PortGroupPlan{}, ErrProtocol
	}
	return result, nil
}
