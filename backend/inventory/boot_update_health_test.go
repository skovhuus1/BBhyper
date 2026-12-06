package inventory

import (
	"strings"
	"testing"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/host-os"
	"virtualization-platform/storage-engine"
	"virtualization-platform/update-engine"
)

func TestBootUpdateHealthRequiresTheApprovedRebootAndManifest(t *testing.T) {
	node, previousBoot, currentBoot, operation := compute.NewID(), compute.NewID(), compute.NewID(), compute.NewID()
	manifest, plan := strings.Repeat("a", 64), strings.Repeat("b", 64)
	target := jobs.BootUpdateHealthTarget{
		AgentID: node, JobStatus: "completed",
		Request: jobs.BootUpdateRequest{BootNodeCommand: update.BootNodeCommand{Action: "reboot", PlanID: plan,
			Revision: strings.Repeat("c", 64), OperationID: operation}},
		Baseline: &jobs.BootUpdateHealthBaseline{BootID: previousBoot, Role: hostos.RoleCompute},
		Prepared: &update.NodePreview{PlanID: plan, ManifestID: manifest, Channel: "stable",
			InstalledVersion: "1.0.0", Version: "1.1.0", Prepared: true, Add: 1, ReviewConfig: []string{}},
	}
	boot := update.ObserveBootNode(&update.BootNodeUpdate{PlanID: plan, Version: "1.1.0", Channel: "stable",
		ScheduledBoot: previousBoot, OperationID: operation, State: "installed"})
	snapshot := agent.Snapshot{AgentID: node, Version: "1.1.0", UpdateBoot: &boot,
		Capabilities: agent.Capabilities{HostRestartBootID: currentBoot, InstallationRole: hostos.RoleCompute},
		UpdateInstall: &update.NodeInstallReceipt{PlanID: plan, ManifestID: manifest, PreviousVersion: "1.0.0",
			Version: "1.1.0", Channel: "stable"},
		GuestRestart: &update.GuestRestartWitness{OperationID: operation, NodeID: node, OldBootID: previousBoot,
			NewBootID: currentBoot, Kind: "update"},
	}
	if code, waiting := postBootReceiptCheck(target, snapshot); code != "" || waiting {
		t.Fatalf("approved update receipt and current boot = %q, waiting %t", code, waiting)
	}
	matching := snapshot
	copyReceipt := *snapshot.UpdateInstall
	copyReceipt.ManifestID = strings.Repeat("d", 64)
	snapshot.UpdateInstall = &copyReceipt
	if code, waiting := postBootReceiptCheck(target, snapshot); code != "update_health_install_not_verified" || waiting {
		t.Fatalf("same version under a different manifest = %q, waiting %t", code, waiting)
	}
	snapshot = matching
	copyWitness := *snapshot.GuestRestart
	copyWitness.OperationID = compute.NewID()
	snapshot.GuestRestart = &copyWitness
	if code, _ := postBootReceiptCheck(target, snapshot); code != "update_health_wrong_boot" {
		t.Fatalf("unrelated boot witness = %q", code)
	}
	snapshot = matching
	installing := *snapshot.UpdateBoot.Update
	installing.State = "rebooting"
	current := update.ObserveBootNode(&installing)
	snapshot.UpdateBoot = &current
	if code, waiting := postBootReceiptCheck(target, snapshot); code != "update_health_waiting_for_installation" || !waiting {
		t.Fatalf("reboot acceptance was treated as successful installation: %q, waiting %t", code, waiting)
	}
}

func TestBootUpdateHealthReportsMissingPoolsAndFailedServices(t *testing.T) {
	report := agent.UpdateHostHealth{Kernel: "6.12.79", KernelBootFiles: true,
		Services: []agent.UpdateServiceHealth{{Unit: "bbh-agent.service", State: "active"}, {Unit: "bbh-web.service", State: "failed"}}}
	if check := serviceHealthCheck(report); check.Code != "update_health_services_unready" || len(check.Affected) != 1 {
		t.Fatalf("service failure not reported: %+v", check)
	}
	snapshot := agent.Snapshot{Kernel: "6.12.78", Capabilities: agent.Capabilities{ZFS: &storage.ZFSInventory{
		State: "available", Pools: []storage.ZFSPool{{GUID: "4", Name: "different-pool", Health: "ONLINE"}},
	}}}
	if check := kernelHealthCheck(snapshot, report); check.Code != "update_health_kernel_unconfirmed" {
		t.Fatalf("kernel probes disagreed without blocking: %+v", check)
	}
	baseline := &jobs.BootUpdateHealthBaseline{Role: hostos.RoleQuorum, StorageState: "available",
		Pools: []jobs.BootUpdatePoolBaseline{{GUID: "3", Name: "original-pool", VdevFailures: 1}}}
	if check := postBootStorageCheck(baseline, snapshot); check.Code != "update_health_pools_unready" ||
		len(check.Affected) != 1 || check.Affected[0] != "original-pool" {
		t.Fatalf("replacement pool accepted: %+v", check)
	}
}

func TestBootUpdateHealthDoesNotAcceptQuorumWithTargetOffline(t *testing.T) {
	clusterID, node := compute.NewID(), compute.NewID()
	observation := cluster.QuorumObservation{State: cluster.QuorumConfirmed, ClusterID: clusterID, ObservedAt: time.Now(),
		LeaderID: "0000000000000002", Voters: 3, VotesRequired: 2, Members: []cluster.QuorumObservedMember{
			{ID: "0000000000000001", Name: node},
			{ID: "0000000000000002", Name: compute.NewID(), ContactConfirmed: true},
			{ID: "0000000000000003", Name: compute.NewID(), ContactConfirmed: true},
		}}
	if postBootQuorumReady(observation, clusterID, node, hostos.RoleQuorum) {
		t.Fatal("cluster majority hid the restarted voter missing from quorum")
	}
	observation.Members[0].ContactConfirmed = true
	if !postBootQuorumReady(observation, clusterID, node, hostos.RoleQuorum) {
		t.Fatal("the restarted voter was not confirmed")
	}
}
