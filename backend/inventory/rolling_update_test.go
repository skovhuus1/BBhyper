package inventory

import (
	"slices"
	"testing"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/storage-engine"
)

func TestRollingUpdateProjectsQuorumWithoutTheTargetVoter(t *testing.T) {
	first, second, third, computeOnly := compute.NewID(), compute.NewID(), compute.NewID(), compute.NewID()
	status := cluster.QuorumObservation{
		State: cluster.QuorumConfirmed, ClusterID: compute.NewID(), ObservedAt: time.Now(), LeaderID: "0000000000000001",
		Voters: 3, VotesRequired: 2, Members: []cluster.QuorumObservedMember{
			{ID: "0000000000000001", Name: first, ContactConfirmed: true},
			{ID: "0000000000000002", Name: second, ContactConfirmed: true},
			{ID: "0000000000000003", Name: third, ContactConfirmed: true},
		},
	}
	var node RollingUpdateNode
	if code := rollingQuorumCheck(&node, status, status.ClusterID, first); code != "" || !node.Voter || !node.Leader || node.VotesAfter != 2 {
		t.Fatalf("healthy voter projection = %+v, %q", node, code)
	}
	status.Members[2].ContactConfirmed = false
	node = RollingUpdateNode{}
	if code := rollingQuorumCheck(&node, status, status.ClusterID, second); code != "quorum_votes_insufficient" || node.VotesAfter != 1 {
		t.Fatalf("rebooting a voter would lose quorum: %+v, %q", node, code)
	}
	node = RollingUpdateNode{}
	if code := rollingQuorumCheck(&node, status, status.ClusterID, computeOnly); code != "" || node.Voter || node.VotesAfter != 2 {
		t.Fatalf("a non-voter did not remove a vote: %+v, %q", node, code)
	}
	status.Members[2].Name = "unmapped"
	if code := rollingQuorumCheck(&RollingUpdateNode{}, status, status.ClusterID, first); code != "quorum_voters_unidentified" {
		t.Fatalf("unmapped voter returned %q", code)
	}
}

func TestRollingUpdateOrderRequiresAllSelectedHostsToPass(t *testing.T) {
	nodes := []RollingUpdateNode{
		{ID: "leader", Name: "Alpha", Leader: true, Voter: true},
		{ID: "voter", Name: "Beta", Voter: true},
		{ID: "compute", Name: "Gamma"},
		{ID: "current", Name: "Delta", AlreadyCurrent: true},
	}
	order, ready := rollingUpdateOrder(nodes)
	if !ready || !slices.Equal(order, []string{"compute", "voter", "leader"}) {
		t.Fatalf("order = %v, ready = %t", order, ready)
	}
	nodes[3].Checks = []RollingUpdateCheck{{ID: "quorum", Code: "quorum_unconfirmed"}}
	if order, ready := rollingUpdateOrder(nodes); ready || len(order) != 0 {
		t.Fatalf("a blocked host must also prevent ordering when already updated: %v, %t", order, ready)
	}
}

func TestRollingUpdateRefusesUnknownDiskHealthAndCapacity(t *testing.T) {
	healthy, failed := true, false
	disks := &agent.DiskInventory{Devices: []agent.Disk{{Device: "/dev/a", SMART: &healthy}, {Device: "/dev/b"}}}
	if check := rollingHardwareCheck(disks); check.Code != "smart_unconfirmed" || !slices.Equal(check.Affected, []string{"/dev/b"}) {
		t.Fatalf("unknown disk health = %+v", check)
	}
	disks.Devices[1].SMART = &failed
	if check := rollingHardwareCheck(disks); check.Code != "smart_failed" {
		t.Fatalf("failed disk health = %+v", check)
	}
	node := compute.NewID()
	inventory := agent.Snapshot{AgentID: node}
	reserve := cluster.MaintenanceReserve{
		Plan:   &cluster.HAAdmissionPlan{Hosts: []cluster.HAHostBudget{{NodeID: node}}},
		Report: &cluster.HAAdmissionReport{Covered: true},
	}
	if got := rollingReserveCheck(reserve, inventory, ""); got != "ha_reserve_hosts_unavailable" {
		t.Fatalf("reserve with missing live lease = %q", got)
	}
}

func TestRollingUpdateRequiresRedundancyForTheGuestPool(t *testing.T) {
	snapshot := agent.Snapshot{
		Capabilities: agent.Capabilities{ZFS: &storage.ZFSInventory{
			State: "available", Pools: []storage.ZFSPool{
				{Name: "guest-pool", GUID: "1", Health: "ONLINE", VMPlacement: &storage.ZFSVMPlacement{VdevFailures: 1}},
			},
		}},
		Resources: []agent.Resource{{Kind: "vm", Name: "VM", SystemDiskZFSPoolGUID: "1"}},
	}
	if check := rollingStorageCheck(snapshot); check.Code != "" {
		t.Fatalf("mirrored guest pool = %+v", check)
	}
	snapshot.Resources[0].SystemDiskZFSPoolGUID = "2"
	if check := rollingStorageCheck(snapshot); check.Code != "storage_redundancy_unconfirmed" || !slices.Equal(check.Affected, []string{"VM"}) {
		t.Fatalf("unidentified guest pool = %+v", check)
	}
}
