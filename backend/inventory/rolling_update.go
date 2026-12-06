package inventory

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/errgroup"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/backup-engine"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/host-os"
	"virtualization-platform/update-engine"
)

type RollingUpdatePreflight struct {
	ClusterID  string              `json:"clusterId"`
	Cluster    string              `json:"cluster"`
	ManifestID string              `json:"manifestId"`
	Channel    string              `json:"channel"`
	CheckedAt  time.Time           `json:"checkedAt"`
	Ready      bool                `json:"ready"`
	Revision   string              `json:"revision,omitempty"`
	Hosts      []RollingUpdateNode `json:"hosts"`
	Order      []string            `json:"order"`
}

type RollingUpdateNode struct {
	ID             string               `json:"id"`
	Name           string               `json:"name"`
	Version        string               `json:"version,omitempty"`
	TargetVersion  string               `json:"targetVersion,omitempty"`
	PreparationID  string               `json:"preparationId,omitempty"`
	AlreadyCurrent bool                 `json:"alreadyCurrent"`
	Leader         bool                 `json:"leader"`
	Voter          bool                 `json:"voter"`
	VotesAfter     int                  `json:"votesAfter,omitempty"`
	VotesRequired  int                  `json:"votesRequired,omitempty"`
	Checks         []RollingUpdateCheck `json:"checks"`
	nodeID         string
	planID         string
	inspection     jobs.RollingHostInspection
}

type RollingUpdateCheck = jobs.RollingUpdateCheck

type rollingUpdateTarget struct {
	id, name, agentID, preparationID string
	prepared                         *update.NodePreview
	pauseID, reservationID           string
}

func (s *Service) RollingUpdatePreflight(ctx context.Context, org, clusterID, channel, manifestID string) (RollingUpdatePreflight, error) {
	work, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	report := RollingUpdatePreflight{ClusterID: clusterID, Channel: channel, ManifestID: manifestID, CheckedAt: time.Now().UTC(),
		Hosts: []RollingUpdateNode{}, Order: []string{}}
	targets, err := s.rollingUpdateTargets(work, org, &report)
	if err != nil {
		return RollingUpdatePreflight{}, err
	}
	report.Hosts = make([]RollingUpdateNode, len(targets))
	allowed := make(map[string]bool, len(targets))
	for _, target := range targets {
		allowed[target.id] = true
	}
	reserve := s.rollingReserve(work, targets)
	var observers errgroup.Group
	observers.SetLimit(4)
	for index, target := range targets {
		observers.Go(func() error {
			report.Hosts[index] = s.rollingUpdateNode(work, org, target, report.Channel, report.ManifestID, reserve, allowed)
			return nil
		})
	}
	_ = observers.Wait()
	report.Order, report.Ready = rollingUpdateOrder(report.Hosts)
	if report.Ready {
		report.Revision = report.ApprovalPlan().Revision()
	}
	return report, nil
}

func (report RollingUpdatePreflight) ApprovalPlan() jobs.RollingUpdatePlan {
	plan := jobs.RollingUpdatePlan{
		ClusterID: report.ClusterID, Cluster: report.Cluster, ManifestID: report.ManifestID, Channel: report.Channel,
	}
	hosts := make(map[string]RollingUpdateNode, len(report.Hosts))
	for _, host := range report.Hosts {
		hosts[host.ID] = host
		plan.Members = append(plan.Members, host.ID)
	}
	slices.Sort(plan.Members)
	for _, id := range report.Order {
		host := hosts[id]
		plan.Hosts = append(plan.Hosts, jobs.RollingUpdateHost{ID: id, Name: host.Name, NodeID: host.nodeID,
			Version: host.Version, TargetVersion: host.TargetVersion, PreparationID: host.PreparationID, PlanID: host.planID})
	}
	return plan
}

func (s *Service) rollingReserve(ctx context.Context, targets []rollingUpdateTarget) cluster.MaintenanceReserve {
	quorum := s.liveMigrationQuorum
	if quorum == nil {
		return cluster.MaintenanceReserve{}
	}
	authority, closeQuorum, err := cluster.OpenLiveMigrationAuthority(ctx, quorum.scope, quorum.connection)
	if err != nil {
		return cluster.MaintenanceReserve{}
	}
	defer closeQuorum()
	nodes := make([]string, len(targets))
	for i, target := range targets {
		nodes[i] = target.agentID
	}
	reserve, _ := authority.ObserveMaintenanceReserve(ctx, nodes)
	return reserve
}

func (s *Service) rollingUpdateTargets(ctx context.Context, org string, report *RollingUpdatePreflight) ([]rollingUpdateTarget, error) {
	var targets []rollingUpdateTarget
	err := pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, "SELECT name FROM host_clusters WHERE id=$1 AND organization_id=$2", report.ClusterID, org).
			Scan(&report.Cluster)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT host.id::text,host.name,host.agent_id::text,COALESCE(prepared.id::text,''),prepared.result
			FROM host_connections host LEFT JOIN LATERAL (
				SELECT id,result FROM jobs WHERE organization_id=host.organization_id AND host_id=host.id
				AND kind=$5 AND status='completed' AND request->>'manifestId'=$3 AND request->>'channel'=$4
				ORDER BY finished_at DESC,id LIMIT 1
			) prepared ON true WHERE host.organization_id=$1 AND host.cluster_id=$2
			ORDER BY lower(host.name),host.name,host.id`, org, report.ClusterID, report.ManifestID, report.Channel, jobs.PrepareUpdate)
		if err != nil {
			return err
		}
		targets, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (rollingUpdateTarget, error) {
			var target rollingUpdateTarget
			err := row.Scan(&target.id, &target.name, &target.agentID, &target.preparationID, &target.prepared)
			return target, err
		})
		return err
	})
	return targets, err
}

func (s *Service) rollingUpdateNode(ctx context.Context, org string, target rollingUpdateTarget, channel, manifestID string,
	reserve cluster.MaintenanceReserve, allowed map[string]bool,
) RollingUpdateNode {
	node := RollingUpdateNode{ID: target.id, Name: target.name, PreparationID: target.preparationID, nodeID: target.agentID}
	client, agentID, err := s.connectAgent(ctx, s.db, org, target.id)
	if err != nil {
		node.Checks = []RollingUpdateCheck{{ID: "host", Code: "host_unreachable"}}
		return node
	}
	defer client.Close()
	snapshot, err := client.Inventory(ctx)
	if err != nil || agentID != target.agentID || snapshot.AgentID != agentID {
		node.Checks = []RollingUpdateCheck{{ID: "host", Code: "host_unreachable"}}
		return node
	}
	node.Version = snapshot.Version
	host, present := reserve.Hosts[agentID]
	switch {
	case !present || !agent.ValidID(snapshot.Capabilities.HostRestartBootID) || host.Boot.BootID != snapshot.Capabilities.HostRestartBootID:
		node.addCheck("host", "boot_unconfirmed")
	case target.pauseID == "" && host.Placement.Paused:
		node.addCheck("host", "placement_paused")
	case target.pauseID != "" && (!host.Placement.Paused || host.Placement.Revision != target.pauseID):
		node.addCheck("host", "rolling_update_placement_changed")
	default:
		node.addCheck("host", "")
	}
	observation, err := client.QuorumObservation(ctx, agentID)
	if err != nil || s.liveMigrationQuorum == nil {
		node.addCheck("quorum", "quorum_unconfirmed")
	} else {
		node.addCheck("quorum", rollingQuorumCheck(&node, observation, s.liveMigrationQuorum.scope.ClusterID, agentID))
	}
	node.Checks = append(node.Checks, rollingHardwareCheck(snapshot.Disks), rollingStorageCheck(snapshot))
	node.AlreadyCurrent = snapshot.UpdateInstall != nil && snapshot.UpdateInstall.Valid() && snapshot.UpdateInstall.ManifestID == manifestID &&
		snapshot.UpdateInstall.Channel == channel && snapshot.UpdateInstall.Version == snapshot.Version
	if node.AlreadyCurrent {
		node.TargetVersion = snapshot.Version
		node.addCheck("version", "")
	} else {
		node.addCheck("version", rollingVersionCheck(ctx, client, &node, snapshot, target, channel, manifestID))
	}
	node.addCheck("reserve", rollingReserveCheck(reserve, snapshot, target.pauseID))
	if snapshot.UpdateBoot != nil {
		node.inspection.Boot = *snapshot.UpdateBoot
	}
	if hostos.GuestRuntimeAllowed(snapshot.Capabilities.InstallationRole) {
		node.Checks = append(node.Checks, rollingBackupCheck(ctx, client, snapshot))
		node.Checks = append(node.Checks, s.rollingGuestCheck(ctx, org, target, snapshot, allowed, &node.inspection))
	}
	return node
}

func (node *RollingUpdateNode) addCheck(id, code string) {
	node.Checks = append(node.Checks, RollingUpdateCheck{ID: id, Code: code})
}

func rollingQuorumCheck(node *RollingUpdateNode, observed cluster.QuorumObservation, clusterID, agentID string) string {
	if !observed.Valid() || observed.State != cluster.QuorumConfirmed || observed.ClusterID != clusterID || observed.LeaderID == "" {
		return "quorum_unconfirmed"
	}
	voters := make(map[string]bool)
	node.VotesRequired = observed.VotesRequired
	for _, peer := range observed.Members {
		if peer.Learner {
			continue
		}
		if !agent.ValidID(peer.Name) || voters[peer.Name] {
			return "quorum_voters_unidentified"
		}
		voters[peer.Name] = true
		if peer.Name == agentID {
			node.Voter = true
			node.Leader = peer.ID == observed.LeaderID
		} else if peer.ContactConfirmed {
			node.VotesAfter++
		}
	}
	if node.VotesAfter < node.VotesRequired {
		return "quorum_votes_insufficient"
	}
	return ""
}

func rollingHardwareCheck(disks *agent.DiskInventory) RollingUpdateCheck {
	result := RollingUpdateCheck{ID: "hardware"}
	if disks == nil || len(disks.Devices) == 0 || time.Duration(disks.AgeSeconds)*time.Second >= agent.MaxDiskInventoryAge {
		result.Code = "smart_unconfirmed"
		return result
	}
	unconfirmed := false
	for _, disk := range disks.Devices {
		switch {
		case disk.SMART == nil:
			unconfirmed = true
			result.Affected = append(result.Affected, disk.Device)
		case !*disk.SMART:
			result.Code = "smart_failed"
			result.Affected = append(result.Affected, disk.Device)
		}
	}
	if result.Code == "" && unconfirmed {
		result.Code = "smart_unconfirmed"
	}
	return result
}

func rollingStorageCheck(snapshot agent.Snapshot) RollingUpdateCheck {
	result := RollingUpdateCheck{ID: "storage"}
	zfs := snapshot.Capabilities.ZFS
	if zfs == nil || zfs.State != "available" || len(zfs.Pools) == 0 {
		// Nodes without a guest runtime need no VM volume. A configured
		// storage inventory still has to be readable.
		if !hostos.GuestRuntimeAllowed(snapshot.Capabilities.InstallationRole) && zfs != nil &&
			(zfs.State == "unsupported" || zfs.State == "available") {
			return result
		}
		result.Code = "storage_unconfirmed"
		return result
	}
	pools := make(map[string]bool, len(zfs.Pools))
	for _, pool := range zfs.Pools {
		healthy := pool.Health == "ONLINE" && pool.VMPlacement != nil && pool.VMPlacement.VdevFailures > 0
		pools[pool.GUID] = healthy
		if !healthy {
			result.Affected = append(result.Affected, pool.Name)
		}
	}
	for _, resource := range snapshot.Resources {
		if resource.Kind == "vm" && !pools[resource.SystemDiskZFSPoolGUID] {
			result.Affected = append(result.Affected, resource.Name)
		}
	}
	if len(result.Affected) != 0 {
		result.Code = "storage_redundancy_unconfirmed"
	}
	return result
}

func rollingVersionCheck(ctx context.Context, client *agent.Client, node *RollingUpdateNode, snapshot agent.Snapshot,
	target rollingUpdateTarget, channel, manifestID string,
) string {
	caps := snapshot.Capabilities
	if !caps.BootUpdates || !caps.BootReboot || snapshot.UpdateBoot == nil || !snapshot.UpdateBoot.Valid() {
		return "boot_update_unavailable"
	}
	if current := snapshot.UpdateBoot.Update; target.reservationID != "" {
		if current == nil || current.State != "scheduled" || current.OperationID != target.reservationID ||
			current.ScheduledBoot != caps.HostRestartBootID || current.ReplaceConfig || target.prepared == nil ||
			current.PlanID != target.prepared.PlanID || current.Version != target.prepared.Version || current.Channel != channel {
			return "boot_update_busy"
		}
	} else if current != nil {
		switch current.State {
		case "installed", "canceled", "not_scheduled":
		default:
			return "boot_update_busy"
		}
	}
	if target.prepared == nil || !target.prepared.Prepared || !target.prepared.Valid(manifestID, channel, target.prepared.PlanID) ||
		target.prepared.InstalledVersion != snapshot.Version {
		return "package_not_prepared"
	}
	node.TargetVersion = target.prepared.Version
	node.planID = target.prepared.PlanID
	current, err := client.PlanUpdate(ctx, snapshot.AgentID, manifestID, agent.UpdatePlanRequest{Channel: channel})
	if err != nil || !current.Valid(manifestID, channel, "") || current.PlanID != target.prepared.PlanID ||
		current.InstalledVersion != snapshot.Version || current.Version != target.prepared.Version {
		return "package_plan_changed"
	}
	if len(current.ReviewConfig) != 0 {
		return "package_config_review"
	}
	return ""
}

func rollingReserveCheck(reserve cluster.MaintenanceReserve, snapshot agent.Snapshot, pauseID string) string {
	if reserve.Plan == nil || reserve.Report == nil {
		return "ha_reserve_unconfirmed"
	}
	if !reserve.Report.Covered {
		return "ha_reserve_insufficient"
	}
	targetCovered := !hostos.GuestRuntimeAllowed(snapshot.Capabilities.InstallationRole)
	for _, budget := range reserve.Plan.Hosts {
		host, present := reserve.Hosts[budget.NodeID]
		expectedPause := pauseID != "" && budget.NodeID == snapshot.AgentID && host.Placement.Revision == pauseID
		if !present || (host.Placement.Paused && !expectedPause) {
			return "ha_reserve_hosts_unavailable"
		}
		targetCovered = targetCovered || budget.NodeID == snapshot.AgentID
	}
	if !targetCovered {
		return "ha_reserve_unconfirmed"
	}
	return ""
}

func rollingBackupCheck(ctx context.Context, client *agent.Client, snapshot agent.Snapshot) RollingUpdateCheck {
	result := RollingUpdateCheck{ID: "backup"}
	var guests []agent.Resource
	for _, resource := range snapshot.Resources {
		if resource.Kind == "vm" {
			guests = append(guests, resource)
		}
	}
	if len(guests) == 0 {
		return result
	}
	catalog, err := client.BackupCatalog(ctx, snapshot.AgentID, backup.CatalogQuery{})
	if err != nil {
		result.Code = "backup_catalog_unconfirmed"
		return result
	}
	for _, guest := range guests {
		if !rollingBackupVerified(ctx, client, snapshot.AgentID, guest.ExternalID, catalog.Repositories) {
			result.Affected = append(result.Affected, guest.Name)
		}
	}
	if len(result.Affected) != 0 {
		result.Code = "backup_restore_unconfirmed"
	}
	return result
}

func rollingBackupVerified(ctx context.Context, client *agent.Client, node, vm string, repositories []backup.RepositorySummary) bool {
	for _, repo := range repositories {
		if !repo.Available || ctx.Err() != nil {
			continue
		}
		latest := backup.CatalogQuery{RepositoryID: repo.ID, VMID: vm, Limit: 1}
		current, err := client.BackupCatalog(ctx, node, latest)
		if err != nil || len(current.Points) != 1 {
			continue
		}
		point := current.Points[0]
		query := backup.CatalogQuery{RepositoryID: repo.ID, PointID: point.ID, ExpectedManifestSHA256: point.ManifestSHA256, Limit: 1}
		exact, err := client.BackupCatalog(ctx, node, query)
		if errors.Is(err, agent.VMError{Code: "invalid_backup_catalog"}) {
			// Older agents bind reports to the manifest they opened, but reject
			// the expected digest field. Recheck that the same point was current.
			query.ExpectedManifestSHA256 = ""
			exact, err = client.BackupCatalog(ctx, node, query)
			if err == nil {
				confirmed, confirmErr := client.BackupCatalog(ctx, node, latest)
				if confirmErr != nil || len(confirmed.Points) != 1 ||
					confirmed.Points[0].ID != point.ID || confirmed.Points[0].ManifestSHA256 != point.ManifestSHA256 {
					continue
				}
			}
		}
		if err != nil {
			continue
		}
		for _, report := range exact.Reports {
			if report.RestoreTested && report.IntegrityVerified && report.CleanupCompleted && !report.Failed {
				return true
			}
		}
	}
	return false
}

func (s *Service) rollingGuestCheck(ctx context.Context, org string, target rollingUpdateTarget,
	snapshot agent.Snapshot, allowed map[string]bool, inspection *jobs.RollingHostInspection,
) RollingUpdateCheck {
	result := RollingUpdateCheck{ID: "guests"}
	preview, err := s.previewHostEvacuation(ctx, org, target.id, snapshot)
	if err != nil || len(preview.Unverified) != 0 {
		result.Code = "evacuation_inventory_unavailable"
		return result
	}
	inspection.EvacuationRevision = preview.Revision
	for _, vm := range preview.Workloads {
		ready := false
		for _, destination := range vm.Destinations {
			if destination.Status != "cluster_confirmed" || !allowed[destination.ID] || ctx.Err() != nil {
				continue
			}
			checked, _, err := s.inspectLiveMigrationDestination(ctx, org, target.id, vm.ID, destination.ID, compute.NewID())
			if err == nil && checked.Status == migrationChecksConfirmed {
				ready = true
				break
			}
		}
		if !ready {
			result.Affected = append(result.Affected, vm.Name)
		}
	}
	if len(result.Affected) != 0 {
		result.Code = "evacuation_guest_blocked"
	} else {
		for _, vm := range preview.Plan {
			vm.Destinations = slices.DeleteFunc(slices.Clone(vm.Destinations), func(id string) bool { return !allowed[id] })
			inspection.Workloads = append(inspection.Workloads, vm)
		}
	}
	return result
}

func rollingUpdateOrder(nodes []RollingUpdateNode) ([]string, bool) {
	order := []string{}
	if len(nodes) < 2 {
		return order, false
	}
	var ready []RollingUpdateNode
	for _, node := range nodes {
		if slices.ContainsFunc(node.Checks, func(check RollingUpdateCheck) bool { return check.Code != "" }) {
			return order, false
		}
		if !node.AlreadyCurrent {
			if len(ready) > 0 && node.TargetVersion != ready[0].TargetVersion {
				return order, false
			}
			ready = append(ready, node)
		}
	}
	rank := func(node RollingUpdateNode) int {
		switch {
		case node.Leader:
			return 2
		case node.Voter:
			return 1
		default:
			return 0
		}
	}
	slices.SortStableFunc(ready, func(a, b RollingUpdateNode) int {
		if delta := rank(a) - rank(b); delta != 0 {
			return delta
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	for _, node := range ready {
		order = append(order, node.ID)
	}
	return order, len(order) > 0
}
