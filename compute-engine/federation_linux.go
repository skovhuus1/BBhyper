package compute

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/network-engine"
)

type mappedPort struct {
	Slot                            uint8
	Home, Local                     uint16
	HomeGeneration, LocalGeneration string
}
type federationRule struct {
	HomeCluster, LocalCluster, VM, Node string
	Ports                               []mappedPort
}

// Project only network attachment IDs for comparison. MAC, model, NIC
// ordering, traffic limits, guest policy and the other VM hardware must match.
func (rule federationRule) homeDefinition(d Definition) (Definition, error) {
	adapters := d.NetworkAdapters()
	if len(rule.Ports) != len(adapters) {
		return d, network.ErrGroupChanged
	}
	additional := d.AdditionalNetworkAdapters.Items()
	for i, a := range adapters {
		p := rule.Ports[i]
		if p.Slot != a.Slot || p.Local != a.VLAN || p.LocalGeneration != a.Generation || p.Home > network.MaxVLAN ||
			(p.Home == 0) != (p.Local == 0) || p.Home == 0 && p.HomeGeneration != "" || p.Home != 0 && (!network.ValidRevision(p.HomeGeneration) || !network.ValidRevision(p.LocalGeneration)) {
			return d, network.ErrGroupChanged
		}
		if p.Slot == 0 {
			d.NetworkVLAN = p.Home
			d.NetworkGeneration = p.HomeGeneration
			continue
		}
		for j := range additional {
			if additional[j].Slot == p.Slot {
				additional[j].VLAN = p.Home
				additional[j].Generation = p.HomeGeneration
			}
		}
	}
	var err error
	d.AdditionalNetworkAdapters, err = NewVMAdditionalNetworkAdapters(additional)
	return d, err
}

func vmAuthority(d Definition) (string, Definition, error) {
	vm := d.Ownership.VM
	if !ValidID(vm.ID) || vm.ID != d.ID || !ValidID(vm.ClusterID) {
		return "", d, ErrFailoverDefinition
	}
	dir := filepath.Join("/etc/bbhyper/federation", d.ID)
	if _, e := os.Lstat(dir); os.IsNotExist(e) {
		return ownershipDirectory, d, nil
	}
	data, local, e := cluster.FederationPolicy(ownershipDirectory, dir, vm)
	if e != nil {
		return "", d, e
	}
	var policy federationRule
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	node, e := localOwnershipNode()
	if e != nil || dec.Decode(&policy) != nil || dec.Decode(new(any)) != io.EOF || policy.Node != node.NodeID || policy.HomeCluster != vm.ClusterID || policy.LocalCluster != local || policy.VM != vm.ID {
		return "", d, ErrFailoverDefinition
	}
	home, e := policy.homeDefinition(d)
	return dir, home, e
}

func authorizeFederated(ctx context.Context, d Definition, node cluster.NodeBoot, dir string) error {
	if err := d.CheckNetworkGroups(network.GroupsDir); err != nil {
		return err
	}
	return cluster.AuthorizeNodeClaim(ctx, dir, node, d.Ownership)
}
