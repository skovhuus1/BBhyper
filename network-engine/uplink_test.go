package network

import "testing"

func TestUplinkPlanRejectsUnrestrictedTrunksAndStaleIdentity(t *testing.T) {
	for _, invalid := range []UplinkChange{
		{Interface: "eth0"},
		{Interface: "eth0", VLANs: []uint16{1}},
		{Interface: "eth0", VLANs: []uint16{205, 204}},
		{Interface: "eth0", VLANs: []uint16{204, 204}},
		{Interface: "../eth0", VLANs: []uint16{204}},
		{Interface: "eth0", VLANs: []uint16{204}, Remove: true},
		{Interface: "eth0", VLANs: []uint16{204, 205}, Untagged: true},
		{Interface: "eth0", VLANs: []uint16{204, 205}, LANDefault: true},
		{Interface: "eth0", Remove: true, LANDefault: true},
	} {
		if invalid.Valid() {
			t.Errorf("accepted invalid uplink change: %+v", invalid)
		}
	}
	group := UplinkVLAN{VLAN: 204, Generation: GroupRevision("uplink-test")}
	before := UplinkBinding{Operation: "79266d21-b35a-4498-924e-ec773f730803", Groups: []UplinkVLAN{group}}
	after := before
	after.Groups = []UplinkVLAN{{VLAN: 206, Generation: group.Generation}}
	plan := UplinkPlan{
		Device: UplinkDevice{Interface: "eth0", MAC: "02:01:02:03:04:05", Index: 3, MTU: 1500},
		Before: &before, After: &after,
	}
	if plan.Valid() {
		t.Fatal("an existing operation ID could change the trunk")
	}
	after.Operation = "79266d21-b35a-4498-924e-ec773f730804"
	if !plan.Valid() {
		t.Fatal("valid authorized change was rejected")
	}
	after.Untagged, after.LANDefault = true, true
	change := UplinkChange{Interface: "eth0", VLANs: []uint16{206}, Untagged: true, LANDefault: true}
	if !plan.Matches(after.Operation, change) {
		t.Fatal("the plan did not match the authorized default LAN")
	}
	change.Untagged, change.LANDefault = false, false
	if plan.Matches(after.Operation, change) {
		t.Fatal("a default LAN plan was accepted for a trunk request")
	}
}
