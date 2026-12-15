package network

import "testing"

func TestClusterFirewallMemberSelection(t *testing.T) {
	doc := ClusterFirewall{Version: 1, Nodes: []FirewallMember{
		{Name: "east", Ports: []FirewallPort{{Kind: "host", Device: "ens3"}}},
		{Name: "west", Ports: []FirewallPort{{Kind: "host", Device: "ens4"}}},
	}}
	doc.Cluster[0] = GuestRule{Direction: "out", Action: "drop", Protocol: "tcp", Port: 25}
	got, err := doc.ForNode("east")
	if err != nil || len(got.Ports) != 1 || got.Ports[0].Device != "ens3" || got.Cluster != doc.Cluster {
		t.Fatalf("incorrect selection: %v", err)
	}
	if _, err := doc.ForNode("unknown"); err == nil {
		t.Fatal("unknown member accepted")
	}
	doc.Nodes[1].Name = "east"
	if _, err := doc.ForNode("east"); err == nil {
		t.Fatal("ambiguous member accepted")
	}
	doc.Nodes[1].Name = "west"
	doc.Nodes[1].Ports[0].Device = "lo"
	if _, err := doc.ForNode("east"); err == nil {
		t.Fatal("invalid peer accepted")
	}
}
