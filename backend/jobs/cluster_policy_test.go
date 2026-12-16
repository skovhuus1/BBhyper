package jobs

import (
	"testing"
	"virtualization-platform/compute-engine"
)

func TestClusterPolicy(t *testing.T) {
	a, b, c, vm := compute.NewID(), compute.NewID(), compute.NewID(), compute.NewID()
	nodes := []demand{{a, 100, 90, false, false, true}, {b, 100, 20, false, false, true}, {c, 100, 10, false, true, true}}
	moves := []movable{{vm, a, b, 15}}
	p := placementPolicy{High: 80, Low: 60, Reserve: 60, Ready: true}
	check := func(expected string) {
		t.Helper()
		if d := p.choose(nodes, moves); d.Reason != expected {
			t.Fatalf("want %s got %+v", expected, d)
		}
	}
	check("balance")
	nodes[0].Used = 70
	check("balance")
	p.Ready = false
	check("cooldown")
	p.Ready = true
	nodes[0].Used = 50
	check("balanced")
	p.Automatic = true
	p.Pack = true
	check("standby")
	if p.Standby != c {
		t.Fatal(p)
	}
	nodes[0].Used = 90
	check("wake")
	if p.Standby != "" {
		t.Fatal(p)
	}
	p.Reserve = 200
	check("capacity_or_compatibility")
	p.Hardware = true
	nodes[0].Alarm = true
	p.Reserve = 10
	check("hardware")
	nodes[1].Fresh = false
	check("observation")
}
