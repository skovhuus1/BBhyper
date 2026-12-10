package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/storage-engine"
)

const (
	ReplicateLocalDisk           = "vm.storage.replicate"
	ReplicateLocalDiskPermission = "vms.storage.replicate"
	localReplicationOnHost       = "vm_replication_on_host"
)

type LocalReplicationRequest struct {
	VMID                string `json:"vmId"`
	Revision            string `json:"revision"`
	DestinationPoolGUID string `json:"destinationPoolGuid,omitempty"`
	DestinationStoreID  string `json:"destinationStoreId,omitempty"`
	NewReplica          bool   `json:"newReplica,omitempty"`
	Live                bool   `json:"live,omitempty"`
}

type preparedLocalReplication struct {
	LocalReplicationRequest
	SourcePoolGUID string                     `json:"sourcePoolGuid,omitempty"`
	ReplicaID      string                     `json:"replicaId"`
	Base           *storage.VMReplicationBase `json:"base,omitempty"`
	PlanID         string                     `json:"planId,omitempty"`
	PlanRevision   string                     `json:"planRevision,omitempty"`
}

func (request LocalReplicationRequest) validDestination() bool {
	if request.DestinationStoreID != "" {
		return agent.ValidID(request.DestinationStoreID) && request.DestinationPoolGUID == ""
	}
	return !request.Live && storage.ValidZFSGUID(request.DestinationPoolGUID)
}

func (request LocalReplicationRequest) capability() string {
	if request.Live {
		return "vmLiveQcow2Replication"
	}
	if request.DestinationStoreID != "" {
		return "vmQcow2Replication"
	}
	return "vmLocalReplication"
}

func (s *Service) SubmitLocalReplication(ctx context.Context, actor auth.User, host, id string, input LocalReplicationRequest) (Job, error) {
	if !agent.ValidID(host) || !agent.ValidID(id) || !agent.ValidID(input.VMID) ||
		!compute.ValidMediaDigest(input.Revision) || !input.validDestination() {
		return Job{}, ErrInvalid
	}
	request := preparedLocalReplication{LocalReplicationRequest: input, ReplicaID: id}
	return s.submitPreparedVMChange(ctx, actor, host, id, input.VMID, ReplicateLocalDisk, input.capability(), &request,
		func(tx pgx.Tx, target string, prior json.RawMessage) error {
			if prior != nil {
				if err := json.Unmarshal(prior, &request); err != nil {
					return err
				}
				if request.LocalReplicationRequest != input {
					return ErrConflict
				}
				return nil
			}
			return prepareLocalReplication(ctx, tx, actor.OrganizationID, target, &request)
		})
}

func prepareLocalReplication(ctx context.Context, tx pgx.Tx, organization, host string, request *preparedLocalReplication) error {
	vm, err := readReplicationVM(ctx, tx, host, request.VMID)
	if err != nil {
		return err
	}
	return prepareObservedLocalReplication(ctx, tx, organization, host, vm, request)
}

func readReplicationVM(ctx context.Context, tx pgx.Tx, host, id string) (agent.Resource, error) {
	var vm agent.Resource
	if err := tx.QueryRow(ctx, `SELECT observed_state FROM host_resources WHERE host_id=$1
		AND kind='vm' AND external_id=$2 AND present AND observation_valid`, host, id).Scan(&vm); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = ErrNotFound
		}
		return agent.Resource{}, err
	}
	return vm, nil
}

func prepareObservedLocalReplication(ctx context.Context, tx pgx.Tx, organization, host string, vm agent.Resource, request *preparedLocalReplication) error {
	if vm.ConfigurationRevision != request.Revision {
		return agent.VMError{Code: compute.LocalReplicationRevision}
	}
	if request.DestinationStoreID != "" {
		return prepareLocalQCOW2Replication(ctx, tx, organization, host, vm, request)
	}
	if vm.SystemDiskUnavailable || !storage.ValidZFSGUID(vm.SystemDiskZFSPoolGUID) ||
		vm.SystemDiskZFSPoolGUID == request.DestinationPoolGUID {
		return agent.VMError{Code: compute.LocalReplicationUnavailable}
	}
	if err := localReplicationPoolAvailable(ctx, tx, host, request.DestinationPoolGUID); err != nil {
		return err
	}
	request.SourcePoolGUID = vm.SystemDiskZFSPoolGUID
	if request.NewReplica {
		return nil
	}
	var point storage.LocalVMReplicaPoint
	err := tx.QueryRow(ctx, `SELECT result FROM jobs WHERE organization_id=$1 AND host_id=$2
		AND kind='vm.storage.replicate' AND status='completed' AND request->>'vmId'=$3
		AND request->>'destinationPoolGuid'=$4 AND request->>'sourcePoolGuid'=$5
		ORDER BY created_at DESC,id DESC LIMIT 1`, organization, host, request.VMID, request.DestinationPoolGUID,
		request.SourcePoolGUID).Scan(&point)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !agent.ValidID(point.ReplicaID) || !agent.ValidID(point.OperationID) || !storage.ValidZFSGUID(point.VolumeGUID) ||
		!storage.ValidZFSGUID(point.SnapshotGUID) || point.DestinationPoolGUID != request.DestinationPoolGUID {
		return agent.VMError{Code: compute.LocalReplicationConflict}
	}
	request.ReplicaID, request.Base = point.ReplicaID, &point.VMReplicationBase
	return nil
}

func prepareLocalQCOW2Replication(ctx context.Context, tx pgx.Tx, organization, host string, vm agent.Resource, request *preparedLocalReplication) error {
	if err := checkQCOW2ReplicationPower(vm, request.Live); err != nil {
		return err
	}
	destination := request.DestinationStoreID
	if err := localReplicationStoreAvailable(ctx, tx, organization, host, vm, destination); err != nil {
		return err
	}
	if request.NewReplica {
		return nil
	}
	var point compute.LocalQCOW2ReplicaPoint
	err := tx.QueryRow(ctx, `SELECT result FROM jobs WHERE organization_id=$1 AND host_id=$2
		AND kind='vm.storage.replicate' AND status='completed' AND request->>'vmId'=$3
		AND request ? 'destinationStoreId' AND request->>'destinationStoreId'=$4
		ORDER BY created_at DESC,id DESC LIMIT 1`, organization, host, request.VMID, destination).Scan(&point)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !agent.ValidID(point.ReplicaID) || !agent.ValidID(point.OperationID) ||
		!point.Valid(compute.LocalReplicationSpec{
			OperationID: point.OperationID, ReplicaID: point.ReplicaID, DestinationStoreID: destination, Live: point.Live,
		}) {
		return agent.VMError{Code: compute.LocalReplicationConflict}
	}
	request.ReplicaID = point.ReplicaID
	return nil
}

func checkQCOW2ReplicationPower(vm agent.Resource, live bool) error {
	switch {
	case live && (vm.Status != "running" || vm.Paused):
		return agent.VMError{Code: compute.LocalReplicationNeedsStart}
	case live && !vm.QCOW2LiveEligible:
		return agent.VMError{Code: compute.LocalReplicationLiveLayout}
	case !live && vm.Status != "stopped":
		return agent.VMError{Code: compute.LocalReplicationNeedsStop}
	default:
		return nil
	}
}

func localReplicationStoreAvailable(ctx context.Context, tx pgx.Tx, organization, host string, vm agent.Resource, destination string) error {
	if vm.SystemDiskUnavailable || vm.SystemDiskZFSPoolGUID != "" {
		return agent.VMError{Code: compute.LocalReplicationUnavailable}
	}
	if vm.SystemDiskStorageID == destination || slices.ContainsFunc(vm.DataDisks, func(disk agent.VMDataDiskResource) bool {
		return disk.StorageID == destination
	}) {
		return agent.VMError{Code: compute.LocalReplicationStore}
	}
	var stores []backup.LocalBackupStorage
	var available bool
	if err := tx.QueryRow(ctx, `SELECT COALESCE(capabilities->'vmDataStores', '[]'::jsonb),
		COALESCE((capabilities->>'vmQcow2Replication')::boolean,false)
		FROM host_connections WHERE id=$1 AND organization_id=$2`, host, organization).Scan(&stores, &available); err != nil {
		return err
	}
	if !available {
		return agent.VMError{Code: compute.LocalReplicationUnavailable}
	}
	for _, store := range stores {
		if store.ID == destination {
			if store.FreeBytes == 0 {
				return agent.VMError{Code: compute.LocalReplicationSpace}
			}
			return nil
		}
	}
	return agent.VMError{Code: compute.LocalReplicationStore}
}

func localReplicationPoolAvailable(ctx context.Context, tx pgx.Tx, host, destination string) error {
	pools, err := vmStoragePools(ctx, tx, host, false)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(pools, func(pool storage.ZFSPool) bool {
		return pool.GUID == destination && pool.Health == "ONLINE" && pool.VMVolumeAvailableBytes != nil
	}) {
		return agent.VMError{Code: compute.LocalReplicationUnavailable}
	}
	return nil
}

func (s *Service) LocalReplicationHistory(ctx context.Context, organization, host, vm string) ([]Job, error) {
	if !agent.ValidID(host) || !agent.ValidID(vm) {
		return nil, ErrInvalid
	}
	rows, err := s.db.Query(ctx, `SELECT `+columns+` FROM jobs WHERE organization_id=$1 AND host_id=$2 AND
		kind='vm.storage.replicate' AND request->>'vmId'=$3 ORDER BY created_at DESC,id DESC LIMIT 20`, organization, host, vm)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows(make([]Job, 0), rows, func(row pgx.CollectableRow) (Job, error) {
		var job Job
		err := row.Scan(job.destinations()...)
		return job, err
	})
}

func (s *Service) ResumeLocalReplication(ctx context.Context, actor auth.User, id string) error {
	return s.resumeDiskChange(ctx, actor, id, ReplicateLocalDisk)
}

func (s *Service) runLocalReplication(ctx context.Context, job Job) (any, error) {
	var request preparedLocalReplication
	if err := json.Unmarshal(job.Request, &request); err != nil {
		return nil, agent.VMError{Code: "invalid_vm_replication"}
	}
	spec := compute.LocalReplicationSpec{OperationID: job.ID, VMID: request.VMID, Revision: request.Revision,
		DestinationPoolGUID: request.DestinationPoolGUID, DestinationStoreID: request.DestinationStoreID,
		ReplicaID: request.ReplicaID, Base: request.Base, Live: request.Live}
	if !spec.Valid() || (spec.DestinationStoreID == "" && !storage.ValidZFSGUID(request.SourcePoolGUID)) {
		return nil, agent.VMError{Code: "invalid_vm_replication"}
	}
	if s.replicateLocalDisk == nil {
		return nil, agent.VMError{Code: compute.LocalReplicationUnavailable}
	}
	if request.PlanID != "" && job.Phase == "" {
		if err := s.checkLocalReplicationPlan(ctx, job, request); err != nil {
			return nil, err
		}
	}
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	status, err := s.replicateLocalDisk(work, job.OrganizationID, job.HostID, job.ID, spec)
	if err != nil {
		return nil, err
	}
	if !status.Valid(spec) {
		return nil, agent.ErrProtocol
	}
	switch status.State {
	case "pending":
		if job.StartedAt != nil && time.Since(*job.StartedAt) > 12*time.Hour+2*time.Minute {
			return nil, agent.VMError{Code: compute.LocalReplicationUnknown}
		}
		return nil, hostJobPending{localReplicationOnHost}
	case "failed":
		return nil, agent.VMError{Code: status.ErrorCode}
	}
	if status.FilePoint != nil {
		return status.FilePoint, nil
	}
	return status.Point, nil
}
