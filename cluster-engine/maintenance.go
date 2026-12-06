package cluster

import (
	"context"
	"errors"
	"slices"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

type MaintenanceHost struct {
	Boot      NodeBoot
	Placement HostPlacement
}

// MaintenanceReserve ties the configured HA guarantee to live boot leases
// and placement flags from the same authoritative revision.
type MaintenanceReserve struct {
	Hosts  map[string]MaintenanceHost
	Report *HAAdmissionReport
	Plan   *HAAdmissionPlan
}

// ObserveMaintenanceBoot checks a single cloned or restarted host against its
// current quorum identity. A readable policy is not needed to observe a lease.
func (authority *LiveMigrationAuthority) ObserveMaintenanceBoot(ctx context.Context, node string) (NodeBoot, bool, error) {
	if !uuidPattern.MatchString(node) {
		return NodeBoot{}, false, ErrOwnershipConflict
	}
	probe, cancel := context.WithTimeout(ctx, hostPresenceProbe)
	defer cancel()
	store := authority.store
	boot, lease, err := readHostPresence(probe, store.kv, store.clusterID, hostPresenceKey(authority.scope.ClusterID, node), node)
	return boot, lease != clientv3.NoLease, err
}

func (authority *LiveMigrationAuthority) ObserveMaintenanceReserve(ctx context.Context, requested []string) (MaintenanceReserve, error) {
	work, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	store := authority.store
	clusterID := authority.scope.ClusterID
	snapshot, err := store.readHAAdmissionRecord(work, clusterID, haTakeoverAdmissionKey(clusterID))
	if err != nil {
		return MaintenanceReserve{}, err
	}
	result := MaintenanceReserve{Hosts: make(map[string]MaintenanceHost), Plan: snapshot.admission.Plan}
	nodes := slices.Clone(requested)
	if result.Plan != nil {
		for _, host := range result.Plan.Hosts {
			nodes = append(nodes, host.NodeID)
		}
		report, err := store.assessHAAdmissionSnapshot(work, *result.Plan, snapshot, HAProtection{})
		if err != nil {
			return MaintenanceReserve{}, err
		}
		result.Report = &report
	}
	slices.Sort(nodes)
	nodes = slices.Compact(nodes)
	for _, node := range nodes {
		if !uuidPattern.MatchString(node) {
			return MaintenanceReserve{}, ErrOwnershipConflict
		}
	}
	for batch := range slices.Chunk(nodes, 64) {
		operations := make([]clientv3.Op, 0, len(batch)*2)
		for _, node := range batch {
			at := clientv3.WithRev(snapshot.quorumRevision)
			operations = append(operations, clientv3.OpGet(hostPresenceKey(clusterID, node), at),
				clientv3.OpGet(hostPlacementKey(clusterID, node), at))
		}
		observed, err := store.readLiveMigrationHostRanges(work, operations...)
		if err != nil {
			return MaintenanceReserve{}, err
		}
		for index, node := range batch {
			boot, lease, bootErr := decodeHostPresence(observed.Responses[2*index].GetResponseRange().Kvs,
				hostPresenceKey(clusterID, node), node)
			placement, placementErr := decodeHostPlacement(hostPlacementKey(clusterID, node),
				observed.Responses[2*index+1].GetResponseRange().Kvs)
			if err := errors.Join(bootErr, placementErr); err != nil {
				return MaintenanceReserve{}, err
			}
			if lease != clientv3.NoLease {
				result.Hosts[node] = MaintenanceHost{Boot: boot, Placement: placement}
			}
		}
	}
	return result, nil
}
