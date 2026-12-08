package agent

import (
	"context"
	"errors"
	"os"

	"virtualization-platform/compute-engine"
	"virtualization-platform/network-engine"
)

type PortGroupChange struct {
	network.PortGroup
	Action string `json:"action,omitempty"`
	Shared bool   `json:"shared,omitempty"`
}

func (change PortGroupChange) Valid() bool {
	if change.VLAN < 2 || change.VLAN > network.MaxVLAN || change.Generation != "" || change.InternetSharing || (change.Shared && change.Action != "") {
		return false
	}
	switch change.Action {
	case "", "rename":
		return change.PortGroup.Valid()
	case "remove":
		return change.Name == ""
	default:
		return false
	}
}

type PortGroupPlan struct {
	network.PortGroup
	Switch       string `json:"switch"`
	Action       string `json:"action,omitempty"`
	Shared       bool   `json:"shared,omitempty"`
	Revision     string `json:"revision,omitempty"`
	PreviousName string `json:"previousName,omitempty"`
}

func (plan PortGroupPlan) Valid() bool {
	if !plan.PortGroup.Valid() || plan.VLAN == 1 || plan.Switch != network.Switch || plan.Generation != "" || plan.InternetSharing ||
		(plan.Shared && plan.Action != "") {
		return false
	}
	switch plan.Action {
	case "":
		return plan.PreviousName == "" && (plan.Revision == "" || network.ValidRevision(plan.Revision))
	case "rename":
		previous := network.PortGroup{VLAN: plan.VLAN, Name: plan.PreviousName}
		return network.ValidRevision(plan.Revision) && previous.Valid() && previous.Name != plan.Name
	case "remove":
		return network.ValidRevision(plan.Revision) && plan.PreviousName == ""
	default:
		return false
	}
}

func (plan PortGroupPlan) matchesChange(change PortGroupChange) bool {
	return plan.Valid() && plan.VLAN == change.VLAN && plan.Action == change.Action && plan.Shared == change.Shared &&
		(change.Action == "remove" || plan.Name == change.Name)
}

func (l Linux) PlanPortGroup(ctx context.Context, _ string, change PortGroupChange) (PortGroupPlan, error) {
	if !change.Valid() {
		return PortGroupPlan{}, VMError{"invalid_port_group"}
	}
	if err := portGroupHostReady(ctx); err != nil {
		return PortGroupPlan{}, err
	}
	var plan PortGroupPlan
	err := network.WithGroupLock(ctx, network.GroupsDir, func() error {
		current, err := readPortGroup(change.VLAN)
		if err != nil {
			return err
		}
		if current.InternetSharing {
			return VMError{"port_group_in_use"}
		}
		active := current.Revision != "" && !current.Removed
		plan = PortGroupPlan{PortGroup: change.PortGroup, Switch: network.Switch, Action: change.Action,
			Shared: change.Shared, Revision: current.Revision}
		switch {
		case change.Action == "" && active:
			return VMError{"port_group_exists"}
		case change.Action != "" && !active:
			return VMError{"vm_network_missing"}
		case change.Action == "rename":
			plan.PreviousName = current.Name
			if plan.PreviousName == plan.Name {
				return VMError{"port_group_name_unchanged"}
			}
		case change.Action == "remove":
			plan.Name = current.Name
			return requireUnusedPortGroup(ctx, change.VLAN)
		}
		return nil
	})
	return plan, err
}

func (l Linux) ApplyPortGroup(ctx context.Context, id string, plan PortGroupPlan) (PortGroupPlan, error) {
	if !ValidID(id) || !plan.Valid() {
		return PortGroupPlan{}, VMError{"invalid_port_group"}
	}
	if err := portGroupHostReady(ctx); err != nil {
		return PortGroupPlan{}, err
	}
	err := network.WithGroupLock(ctx, network.GroupsDir, func() error {
		current, err := readPortGroup(plan.VLAN)
		if err != nil {
			return err
		}
		if current.InternetSharing {
			return VMError{"port_group_in_use"}
		}
		next := network.GroupRecord{PortGroup: plan.PortGroup, Revision: network.GroupRevision(id), Removed: plan.Action == "remove"}
		next.Generation = next.Revision
		if plan.Action != "" {
			next.Generation = current.Generation
		}
		if current == next {
			return network.SyncGroups(network.GroupsDir)
		}
		if plan.Action == "" && current.Revision != "" && !current.Removed {
			// A shared group must keep the same operation identity on every host.
			if !plan.Shared && plan.Revision == "" && current.Name == plan.Name {
				return network.SyncGroups(network.GroupsDir)
			}
			return VMError{"port_group_exists"}
		}
		if current.Revision != plan.Revision ||
			(plan.Action == "rename" && (current.Removed || current.Name != plan.PreviousName)) ||
			(plan.Action == "remove" && (current.Removed || current.Name != plan.Name)) {
			return VMError{"port_group_plan_changed"}
		}
		if next.Removed {
			if err := requireUnusedPortGroup(ctx, plan.VLAN); err != nil {
				return err
			}
		}
		return network.PublishGroupRecord(network.GroupsDir, next, current.Revision != "" && !current.Removed)
	})
	return plan, err
}

func readPortGroup(vlan uint16) (network.GroupRecord, error) {
	current, err := network.ReadGroupRecord(network.GroupsDir, vlan)
	if errors.Is(err, os.ErrNotExist) {
		return network.GroupRecord{}, nil
	}
	return current, err
}

func requireUnusedPortGroup(ctx context.Context, vlan uint16) error {
	definitions, err := compute.List(compute.DefinitionsDir)
	if err != nil {
		return err
	}
	for _, machine := range definitions {
		for _, adapter := range machine.NetworkAdapters() {
			if adapter.VLAN == vlan {
				return VMError{"port_group_in_use"}
			}
		}
	}
	active, err := network.HasVLANPort(ctx, vlan)
	if err != nil {
		return err
	}
	if active {
		return VMError{"port_group_in_use"}
	}
	return nil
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

func (c *Client) PlanPortGroup(ctx context.Context, agentID, id string, change PortGroupChange) (PortGroupPlan, error) {
	if !ValidID(agentID) || !ValidID(id) || !change.Valid() {
		return PortGroupPlan{}, VMError{"invalid_port_group"}
	}
	plan, err := c.portGroupOperation(ctx, agentID, id, "/preview", change)
	if err == nil && !plan.matchesChange(change) {
		return PortGroupPlan{}, ErrProtocol
	}
	return plan, err
}

func (c *Client) ApplyPortGroup(ctx context.Context, agentID, id string, plan PortGroupPlan) (PortGroupPlan, error) {
	if !ValidID(agentID) || !ValidID(id) || !plan.Valid() {
		return PortGroupPlan{}, VMError{"invalid_port_group"}
	}
	result, err := c.portGroupOperation(ctx, agentID, id, "", plan)
	if err == nil && result != plan {
		return PortGroupPlan{}, ErrProtocol
	}
	return result, err
}

func (c *Client) portGroupOperation(ctx context.Context, agentID, id, suffix string, input any) (PortGroupPlan, error) {
	var result PortGroupPlan
	if err := c.jsonOperation(ctx, agentID, "/v1/network/port-groups/"+id+suffix, input, &result); err != nil {
		var response *HTTPError
		if errors.As(err, &response) && response.Status == 404 {
			return PortGroupPlan{}, VMError{"vm_network_unavailable"}
		}
		return PortGroupPlan{}, err
	}
	return result, nil
}
