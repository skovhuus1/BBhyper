package inventory

import (
	"context"
	"slices"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/host-os"
	"virtualization-platform/storage-engine"
)

type BootUpdateHealthReport struct {
	HostID         string               `json:"hostId"`
	OperationID    string               `json:"operationId"`
	State          string               `json:"state"`
	CheckedAt      time.Time            `json:"checkedAt"`
	Version        string               `json:"version,omitempty"`
	PreviousKernel string               `json:"previousKernel,omitempty"`
	Kernel         string               `json:"kernel,omitempty"`
	BootID         string               `json:"bootId,omitempty"`
	Checks         []RollingUpdateCheck `json:"checks"`
}

// VerifyBootUpdateHealth binds observations to the approved reboot, not just
// a reachable agent or a previous receipt for the same software version.
func (s *Service) VerifyBootUpdateHealth(ctx context.Context, org string, target jobs.BootUpdateHealthTarget) BootUpdateHealthReport {
	work, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	report := BootUpdateHealthReport{HostID: target.HostID, OperationID: target.Request.OperationID,
		CheckedAt: time.Now().UTC(), State: "waiting", Checks: []RollingUpdateCheck{}}
	if target.Baseline != nil {
		report.PreviousKernel = target.Baseline.Kernel
	}
	if target.JobStatus == "failed" || target.JobStatus == "canceled" {
		report.State = "needs_attention"
		report.Checks = append(report.Checks, RollingUpdateCheck{ID: "reboot", Code: "update_reboot_not_accepted"})
		return report
	}
	client, connected, err := s.connectAgent(work, s.db, org, target.HostID)
	if err != nil || connected != target.AgentID {
		if client != nil {
			client.Close()
		}
		report.Checks = append(report.Checks, RollingUpdateCheck{ID: "reboot", Code: "update_health_host_unavailable"})
		return report
	}
	defer client.Close()
	snapshot, err := client.Inventory(work)
	if err != nil || snapshot.AgentID != target.AgentID {
		report.Checks = append(report.Checks, RollingUpdateCheck{ID: "reboot", Code: "update_health_host_unavailable"})
		return report
	}
	report.Version, report.Kernel = snapshot.Version, snapshot.Kernel
	code, awaiting := postBootReceiptCheck(target, snapshot)
	report.Checks = append(report.Checks, RollingUpdateCheck{ID: "reboot", Code: code})
	if code != "" {
		if !awaiting {
			report.State = "needs_attention"
		}
		return report
	}
	report.BootID = snapshot.GuestRestart.NewBootID
	health, err := client.UpdateHealth(work, connected)
	if err != nil || health.BootID != report.BootID {
		report.State = "needs_attention"
		report.Checks = append(report.Checks, RollingUpdateCheck{ID: "health", Code: "update_health_unavailable"})
		return report
	}
	report.Checks = append(report.Checks, kernelHealthCheck(snapshot, health), serviceHealthCheck(health),
		s.postBootNetwork(work, org, target, client, health.NetworkLinks), postBootStorageCheck(target.Baseline, snapshot))
	if target.Clustered {
		report.Checks = append(report.Checks, s.postBootMembership(work, target, client, report.BootID))
	}
	report.State = "ready"
	if slices.ContainsFunc(report.Checks, func(check RollingUpdateCheck) bool { return check.Code != "" }) {
		report.State = "needs_attention"
	}
	return report
}

func postBootReceiptCheck(target jobs.BootUpdateHealthTarget, snapshot agent.Snapshot) (code string, awaiting bool) {
	baseline, prepared := target.Baseline, target.Prepared
	if baseline == nil || !agent.ValidID(baseline.BootID) {
		return "update_health_baseline_missing", false
	}
	if prepared == nil || !prepared.Prepared || !prepared.Valid(prepared.ManifestID, prepared.Channel, target.Request.PlanID) {
		return "update_health_plan_missing", false
	}
	current := snapshot.UpdateBoot
	if current == nil || !current.Valid() || current.Update == nil {
		return "update_health_waiting_for_installation", true
	}
	operation := current.Update
	if !target.Request.MatchesResult(*operation) || operation.PlanID != prepared.PlanID || operation.ScheduledBoot != baseline.BootID ||
		operation.Channel != prepared.Channel || operation.Version != prepared.Version {
		// The schedule and reboot use different operation IDs.
		if target.JobStatus == "queued" || target.JobStatus == "running" || target.JobStatus == "retrying" {
			return "update_health_waiting_for_installation", true
		}
		return "update_health_wrong_operation", false
	}
	switch operation.State {
	case "rebooting":
		return "update_health_waiting_for_installation", true
	case "installed":
	default:
		return "update_health_install_failed", false
	}
	install := snapshot.UpdateInstall
	if install == nil || !install.Valid() || install.PlanID != prepared.PlanID || install.ManifestID != prepared.ManifestID ||
		install.Channel != prepared.Channel || install.PreviousVersion != prepared.InstalledVersion ||
		install.Version != prepared.Version || snapshot.Version != install.Version {
		return "update_health_install_not_verified", false
	}
	witness := snapshot.GuestRestart
	if witness == nil {
		return "update_health_waiting_for_boot", true
	}
	if !witness.Valid() || witness.Kind != "update" || witness.OperationID != target.Request.OperationID ||
		witness.NodeID != target.AgentID || witness.OldBootID != baseline.BootID ||
		(snapshot.Capabilities.HostRestartBootID != "" && snapshot.Capabilities.HostRestartBootID != witness.NewBootID) {
		return "update_health_wrong_boot", false
	}
	if snapshot.Capabilities.InstallationRole != baseline.Role {
		return "update_health_role_changed", false
	}
	return "", false
}

func kernelHealthCheck(snapshot agent.Snapshot, health agent.UpdateHostHealth) RollingUpdateCheck {
	result := RollingUpdateCheck{ID: "kernel"}
	if !health.KernelBootFiles || health.Kernel != snapshot.Kernel {
		result.Code = "update_health_kernel_unconfirmed"
	}
	return result
}

func serviceHealthCheck(health agent.UpdateHostHealth) RollingUpdateCheck {
	result := RollingUpdateCheck{ID: "services"}
	for _, unit := range health.Services {
		if unit.State != "active" {
			result.Affected = append(result.Affected, unit.Unit+" ("+unit.State+")")
		}
	}
	if len(result.Affected) != 0 {
		result.Code = "update_health_services_unready"
	}
	return result
}

func (s *Service) postBootNetwork(ctx context.Context, org string, target jobs.BootUpdateHealthTarget,
	client *agent.Client, links []string,
) RollingUpdateCheck {
	result := RollingUpdateCheck{ID: "network"}
	if len(links) == 0 {
		result.Code = "update_health_network_unready"
		return result
	}
	if !target.Clustered || !hostos.GuestRuntimeAllowed(target.Baseline.Role) {
		return result
	}
	setting, err := s.migrationNetworkSetting(s.db.QueryRow(ctx, migrationNetworkSettingQuery, org, target.HostID))
	if err != nil {
		result.Code = "update_health_migration_network_unready"
		return result
	}
	if setting.Endpoint == nil {
		return result
	}
	options, err := client.LiveMigrationNetworkEndpoints(ctx, target.AgentID)
	if err != nil || !slices.Contains(options, *setting.Endpoint) {
		result.Code = "update_health_migration_network_unready"
	}
	return result
}

func postBootStorageCheck(baseline *jobs.BootUpdateHealthBaseline, snapshot agent.Snapshot) RollingUpdateCheck {
	result := RollingUpdateCheck{ID: "storage"}
	zfs := snapshot.Capabilities.ZFS
	if zfs == nil || !zfs.Valid() || baseline.StorageState == "" || baseline.StorageState == "unavailable" ||
		zfs.State == "unavailable" || (baseline.StorageState == "available" && zfs.State != "available") {
		result.Code = "update_health_storage_unconfirmed"
		return result
	}
	for _, expected := range baseline.Pools {
		index := slices.IndexFunc(zfs.Pools, func(pool storage.ZFSPool) bool { return pool.GUID == expected.GUID })
		if index < 0 || zfs.Pools[index].Health != "ONLINE" || (expected.VdevFailures > 0 &&
			(zfs.Pools[index].VMPlacement == nil || zfs.Pools[index].VMPlacement.VdevFailures < expected.VdevFailures)) {
			result.Affected = append(result.Affected, expected.Name)
		}
	}
	if len(result.Affected) != 0 {
		result.Code = "update_health_pools_unready"
	}
	if result.Code == "" && hostos.GuestRuntimeAllowed(baseline.Role) &&
		(!snapshot.Capabilities.KVMDevice || !snapshot.Capabilities.QEMU.Available || !snapshot.Capabilities.LXC.Available ||
			!slices.ContainsFunc(snapshot.Resources, func(resource agent.Resource) bool {
				return resource.Kind == "storage" && resource.Status == "available"
			})) {
		result.Code = "update_health_guest_runtime_unready"
	}
	return result
}

func (s *Service) postBootMembership(ctx context.Context, target jobs.BootUpdateHealthTarget, client *agent.Client,
	bootID string,
) RollingUpdateCheck {
	result := RollingUpdateCheck{ID: "quorum", Code: "update_health_quorum_unconfirmed"}
	config := s.liveMigrationQuorum
	if config == nil {
		return result
	}
	observed, err := client.QuorumObservation(ctx, target.AgentID)
	if err != nil || !postBootQuorumReady(observed, config.scope.ClusterID, target.AgentID, target.Baseline.Role) {
		return result
	}
	authority, closeQuorum, err := cluster.OpenLiveMigrationAuthority(ctx, config.scope, config.connection)
	if err != nil {
		return result
	}
	defer closeQuorum()
	owner, present, err := authority.ObserveMaintenanceBoot(ctx, target.AgentID)
	if err == nil && present && owner.BootID == bootID {
		result.Code = ""
	}
	return result
}

func postBootQuorumReady(observed cluster.QuorumObservation, clusterID, node, role string) bool {
	if !observed.Valid() || observed.State != cluster.QuorumConfirmed || observed.ClusterID != clusterID || observed.LeaderID == "" {
		return false
	}
	memberReady := role != hostos.RoleQuorum
	votes := 0
	for _, member := range observed.Members {
		if member.Name == node {
			if member.Learner || !member.ContactConfirmed {
				return false
			}
			memberReady = true
		}
		if !member.Learner && member.ContactConfirmed {
			votes++
		}
	}
	return memberReady && votes >= observed.VotesRequired
}
