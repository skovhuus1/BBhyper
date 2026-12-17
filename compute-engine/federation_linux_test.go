package compute

import (
	"strings"
	"testing"
	"virtualization-platform/network-engine"
)

func TestFederatedPorts(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	d := Definition{NetworkVLAN: 28, NetworkGeneration: b, NetworkEgressKBps: 1500}
	var err error
	d.AdditionalNetworkAdapters, err = NewVMAdditionalNetworkAdapters([]VMNetworkAdapter{{VMPort: network.VMPort{Slot: 2, VLAN: 33, Generation: b}}})
	if err != nil {
		t.Fatal(err)
	}
	rule := federationRule{Ports: []mappedPort{{0, 10, 28, a, b}, {2, 11, 33, a, b}}}
	home, e := rule.homeDefinition(d)
	if e != nil || home.NetworkVLAN != 10 || home.NetworkGeneration != a || home.NetworkEgressKBps != 1500 || home.AdditionalNetworkAdapters.Items()[0].VLAN != 11 {
		t.Fatal(home, e)
	}
	rule.Ports[1].LocalGeneration = a
	if _, e = rule.homeDefinition(d); e == nil {
		t.Fatal("stale network generation accepted")
	}
	rule.Ports = rule.Ports[:1]
	if _, e = rule.homeDefinition(d); e == nil {
		t.Fatal("missing port accepted")
	}
}
