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
)

const (
	ReplicatePeerDisk           = "vm.storage.replicate-peer"
	ReplicatePeerDiskPermission = "vms.storage.replicate.peer"
	peerReplicationCapture      = "vm_peer_replication_capture"
	peerReplicationTransfer     = "vm_peer_replication_transfer"
	peerReplicationUnconfirmed  = "vm_peer_replication_unconfirmed"
	peerReplicationRevoked      = "vm_peer_replication_permission_revoked"
	peerReplicaFullTransfer     = "vm_peer_replication_full_transfer"
)

type PeerReplicationRequest struct {
	VMID               string `json:"vmId"`
	Revision           string `json:"revision"`
	SourceStoreID      string `json:"sourceStoreId"`
	DestinationHostID  string `json:"destinationHostId"`
	DestinationStoreID string `json:"destinationStoreId"`
	Live               bool   `json:"live,omitempty"`
	NewReplica         bool   `json:"newReplica,omitempty"`
}

func (r PeerReplicationRequest) valid(source string) bool {
	return agent.ValidID(source) && agent.ValidID(r.VMID) && compute.ValidMediaDigest(r.Revision) &&
		agent.ValidID(r.SourceStoreID) && agent.ValidID(r.DestinationHostID) &&
		r.DestinationHostID != source && agent.ValidID(r.DestinationStoreID)
}

type preparedPeerReplication struct {
	PeerReplicationRequest
	ReplicaID          string `json:"replicaId"`
	BasePointID        string `json:"basePointId,omitempty"`
	BaseManifestSHA256 string `json:"baseManifestSha256,omitempty"`
	PlanID             string `json:"planId,omitempty"`
	PlanRevision       string `json:"planRevision,omitempty"`
}

type PeerReplicationResult struct {
	SourcePoint compute.LocalQCOW2ReplicaPoint `json:"sourcePoint"`
	Transfer    backup.ReplicaTransferSpec     `json:"transfer"`
	Receipt     *agent.ReplicaPeerReceipt      `json:"receipt,omitempty"`
}

type PeerReplicationPoint struct {
	Receipt          agent.ReplicaPeerReceipt `json:"receipt"`
	MeasuredAt       time.Time                `json:"measuredAt"`
	ActualRPOSeconds *int64                   `json:"actualRpoSeconds,omitempty"`
}

func (r preparedPeerReplication) sourceSpec(id string) compute.LocalReplicationSpec {
	return compute.LocalReplicationSpec{OperationID: id, VMID: r.VMID, Revision: r.Revision,
		DestinationStoreID: r.SourceStoreID, ReplicaID: r.ReplicaID, Live: r.Live}
}

func (r preparedPeerReplication) copySpec(transfer backup.ReplicaTransferSpec) agent.ReplicaPeerCopy {
	return agent.ReplicaPeerCopy{ReplicaID: r.ReplicaID, SourceStoreID: r.SourceStoreID,
		DestinationStoreID: r.DestinationStoreID, Spec: transfer}
}

func (r preparedPeerReplication) validCheckpoint(id string, result PeerReplicationResult) bool {
	spec := result.Transfer
	return result.SourcePoint.Valid(r.sourceSpec(id)) && spec.Valid() && spec.VMID == r.VMID &&
		spec.PointID == id && spec.ManifestSHA256 == result.SourcePoint.ManifestSHA256 &&
		(spec.BasePointID == "" || spec.BasePointID == r.BasePointID && spec.BaseManifestSHA256 == r.BaseManifestSHA256)
}

func (s *Service) SubmitPeerReplication(ctx context.Context, actor auth.User, host, id string, input PeerReplicationRequest) (Job, error) {
	if !agent.ValidID(id) || !input.valid(host) {
		return Job{}, ErrInvalid
	}
	if !actor.Can(ReplicatePeerDiskPermission) {
		return Job{}, agent.VMError{Code: peerReplicationRevoked}
	}
	request := preparedPeerReplication{PeerReplicationRequest: input, ReplicaID: id}
	return s.submitPreparedVMChange(ctx, actor, host, id, input.VMID, ReplicatePeerDisk, "vmQcow2ReplicaPeer", &request,
		func(tx pgx.Tx, target string, prior json.RawMessage) error {
			if prior != nil {
				if err := json.Unmarshal(prior, &request); err != nil {
					return err
				}
				if request.PeerReplicationRequest != input {
					return ErrConflict
				}
				return nil
			}
			return preparePeerReplication(ctx, tx, actor.OrganizationID, target, &request)
		})
}

func preparePeerReplication(ctx context.Context, tx pgx.Tx, organization, host string, request *preparedPeerReplication) error {
	vm, err := readReplicationVM(ctx, tx, host, request.VMID)
	if err != nil {
		return err
	}
	return prepareObservedPeerReplication(ctx, tx, organization, host, vm, request)
}

func prepareObservedPeerReplication(ctx context.Context, tx pgx.Tx, organization, host string, vm agent.Resource, request *preparedPeerReplication) error {
	if vm.ConfigurationRevision != request.Revision {
		return agent.VMError{Code: compute.LocalReplicationRevision}
	}
	if err := checkQCOW2ReplicationPower(vm, request.Live); err != nil {
		return err
	}
	if err := localReplicationStoreAvailable(ctx, tx, organization, host, vm, request.SourceStoreID); err != nil {
		return err
	}
	if err := peerReplicationTargetAvailable(ctx, tx, organization, request.DestinationHostID, request.DestinationStoreID, true); err != nil {
		return err
	}
	if request.NewReplica {
		return nil
	}
	var previous PeerReplicationResult
	var lastID string
	err := tx.QueryRow(ctx, `SELECT id::text,result FROM jobs WHERE organization_id=$1 AND host_id=$2
		AND kind='vm.storage.replicate-peer' AND status='completed' AND request->>'vmId'=$3
		AND request->>'destinationHostId'=$4 AND request->>'destinationStoreId'=$5 AND request->>'sourceStoreId'=$6
		ORDER BY created_at DESC,id DESC LIMIT 1`, organization, host, request.VMID, request.DestinationHostID,
		request.DestinationStoreID, request.SourceStoreID).Scan(&lastID, &previous)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	receipt := previous.Receipt
	prior := *request
	prior.ReplicaID, prior.Live = previous.SourcePoint.ReplicaID, previous.SourcePoint.Live
	if receipt == nil || !agent.ValidID(prior.ReplicaID) || previous.Transfer.VMID != request.VMID ||
		!previous.SourcePoint.Valid(prior.sourceSpec(lastID)) ||
		!receipt.Valid(lastID, prior.copySpec(previous.Transfer)) || receipt.PointID != lastID ||
		receipt.ManifestSHA256 != previous.SourcePoint.ManifestSHA256 || !receipt.CapturedAt.Equal(previous.SourcePoint.CapturedAt) ||
		receipt.Live != previous.SourcePoint.Live {
		return agent.VMError{Code: compute.LocalReplicationConflict}
	}
	request.ReplicaID, request.BasePointID, request.BaseManifestSHA256 = prior.ReplicaID, lastID, receipt.ManifestSHA256
	return nil
}

func peerReplicationTargetAvailable(ctx context.Context, tx pgx.Tx, organization, host, store string, requireContact bool) error {
	var available bool
	var stores []backup.LocalBackupStorage
	err := tx.QueryRow(ctx, `SELECT COALESCE((capabilities->>'vmQcow2ReplicaPeer')::boolean,false)
		AND (NOT $3::boolean OR (status='reachable' AND COALESCE(last_contact>=now()-interval '2 minutes',false))),
		COALESCE(capabilities->'vmDataStores', '[]'::jsonb) FROM host_connections WHERE id=$1 AND organization_id=$2`,
		host, organization, requireContact).Scan(&available, &stores)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !available) {
		return agent.VMError{Code: "replica_transfer_target_unavailable"}
	}
	if err != nil {
		return err
	}
	index := slices.IndexFunc(stores, func(choice backup.LocalBackupStorage) bool { return choice.ID == store })
	if index < 0 {
		return agent.VMError{Code: "replica_transfer_target_store"}
	}
	if stores[index].FreeBytes == 0 {
		return agent.VMError{Code: "replica_transfer_capacity"}
	}
	return nil
}

func (s *Service) PeerReplicationHistory(ctx context.Context, organization, host, vm string) ([]Job, error) {
	if !agent.ValidID(host) || !agent.ValidID(vm) {
		return nil, ErrInvalid
	}
	rows, err := s.db.Query(ctx, `SELECT `+columns+` FROM jobs WHERE organization_id=$1 AND host_id=$2 AND
		kind='vm.storage.replicate-peer' AND request->>'vmId'=$3 ORDER BY created_at DESC,id DESC LIMIT 20`, organization, host, vm)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows(make([]Job, 0), rows, func(row pgx.CollectableRow) (Job, error) {
		var job Job
		err := row.Scan(job.destinations()...)
		return job, err
	})
}

func (s *Service) LatestPeerReplicationPoint(ctx context.Context, organization, host, vm, destination, store string) (*PeerReplicationPoint, error) {
	if !agent.ValidID(host) || !agent.ValidID(vm) || !agent.ValidID(destination) ||
		!agent.ValidID(store) || host == destination {
		return nil, ErrInvalid
	}
	var result PeerReplicationResult
	var id string
	err := s.db.QueryRow(ctx, `SELECT id::text,result FROM jobs WHERE organization_id=$1 AND host_id=$2
		AND kind='vm.storage.replicate-peer' AND status='completed' AND request->>'vmId'=$3
		AND request->>'destinationHostId'=$4 AND request->>'destinationStoreId'=$5
		ORDER BY created_at DESC,id DESC LIMIT 1`, organization, host, vm, destination, store).Scan(&id, &result)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return confirmedPeerPoint(id, vm, store, result, time.Now().UTC())
}

func confirmedPeerPoint(id, vm, store string, result PeerReplicationResult, now time.Time) (*PeerReplicationPoint, error) {
	receipt := result.Receipt
	copy := agent.ReplicaPeerCopy{ReplicaID: result.SourcePoint.ReplicaID, SourceStoreID: result.SourcePoint.DestinationStoreID,
		DestinationStoreID: store, Spec: result.Transfer}
	if receipt == nil || !copy.Valid() || !receipt.Valid(id, copy) || receipt.VMID != vm || receipt.PointID != id ||
		receipt.ManifestSHA256 != result.SourcePoint.ManifestSHA256 || !receipt.CapturedAt.Equal(result.SourcePoint.CapturedAt) ||
		receipt.Live != result.SourcePoint.Live {
		return nil, agent.ErrProtocol
	}
	point := &PeerReplicationPoint{Receipt: *receipt, MeasuredAt: now}
	if !receipt.CapturedAt.After(point.MeasuredAt) {
		age := int64(point.MeasuredAt.Sub(receipt.CapturedAt) / time.Second)
		point.ActualRPOSeconds = &age
	}
	return point, nil
}

func (s *Service) ResumePeerReplication(ctx context.Context, actor auth.User, id string) error {
	if !actor.Can(ReplicatePeerDiskPermission) {
		return agent.VMError{Code: peerReplicationRevoked}
	}
	return s.resumeDiskChange(ctx, actor, id, ReplicatePeerDisk)
}

func (s *Service) runPeerReplication(ctx context.Context, job Job, lease string) (PeerReplicationResult, error) {
	var request preparedPeerReplication
	if json.Unmarshal(job.Request, &request) != nil || !request.valid(job.HostID) || !request.sourceSpec(job.ID).Valid() {
		return PeerReplicationResult{}, agent.VMError{Code: "invalid_replica_transfer"}
	}
	if s.replicateLocalDisk == nil || s.copyReplicaPoint == nil {
		return PeerReplicationResult{}, agent.VMError{Code: "replica_transfer_unavailable"}
	}
	allowed, err := organizationPermission(ctx, s.db, job.OrganizationID, job.ActorID, ReplicatePeerDiskPermission)
	if err != nil {
		return PeerReplicationResult{}, err
	}
	if !allowed {
		return PeerReplicationResult{}, agent.VMError{Code: peerReplicationRevoked}
	}
	var checkpoint PeerReplicationResult
	if job.Phase == peerReplicationTransfer {
		// Transfer authorization and the sealed checkpoint were committed together.
		// Reconcile the same operation even if the schedule changed afterward.
		if json.Unmarshal(job.Result, &checkpoint) != nil || !request.validCheckpoint(job.ID, checkpoint) || checkpoint.Receipt != nil {
			return PeerReplicationResult{}, agent.VMError{Code: "replica_transfer_integrity"}
		}
	} else {
		if request.PlanID != "" && job.Phase != peerReplicationCapture {
			if err := s.checkPeerReplicationPlan(ctx, job, request); err != nil {
				return PeerReplicationResult{}, err
			}
		}
		checkpoint, err = s.capturePeerReplica(ctx, job, request)
		if err != nil {
			return PeerReplicationResult{}, err
		}
		if !request.validCheckpoint(job.ID, checkpoint) {
			return PeerReplicationResult{}, agent.VMError{Code: "replica_transfer_integrity"}
		}
		if err := s.recordPeerReplicationTransfer(ctx, job, request, lease, checkpoint, peerReplicationTransfer); err != nil {
			return PeerReplicationResult{}, err
		}
	}
	work, stop := context.WithCancel(ctx)
	heartbeat := s.maintainLease(work, stop, job.ID, lease)
	defer func() { stop(); <-heartbeat }()
	receipt, err := s.copyReplicaPoint(work, job.OrganizationID, job.HostID, request.DestinationHostID, job.ID, request.copySpec(checkpoint.Transfer))
	var failure agent.VMError
	if checkpoint.Transfer.BasePointID != "" && errors.As(err, &failure) && failure.Code == agent.ReplicaTransferBaseError {
		checkpoint.Transfer.BasePointID, checkpoint.Transfer.BaseManifestSHA256 = "", ""
		if err := s.recordPeerReplicationTransfer(work, job, request, lease, checkpoint, peerReplicaFullTransfer); err != nil {
			return PeerReplicationResult{}, err
		}
		receipt, err = s.copyReplicaPoint(work, job.OrganizationID, job.HostID, request.DestinationHostID, job.ID, request.copySpec(checkpoint.Transfer))
	}
	if err != nil {
		return PeerReplicationResult{}, err
	}
	if !receipt.Valid(job.ID, request.copySpec(checkpoint.Transfer)) ||
		!receipt.CapturedAt.Equal(checkpoint.SourcePoint.CapturedAt) || receipt.Live != request.Live {
		return PeerReplicationResult{}, agent.VMError{Code: "replica_transfer_integrity"}
	}
	checkpoint.Receipt = &receipt
	return checkpoint, nil
}

func (s *Service) capturePeerReplica(ctx context.Context, job Job, request preparedPeerReplication) (PeerReplicationResult, error) {
	spec := request.sourceSpec(job.ID)
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	status, err := s.replicateLocalDisk(work, job.OrganizationID, job.HostID, job.ID, spec)
	if err != nil {
		return PeerReplicationResult{}, err
	}
	if !status.Valid(spec) {
		return PeerReplicationResult{}, agent.ErrProtocol
	}
	switch status.State {
	case "pending":
		if job.StartedAt != nil && time.Since(*job.StartedAt) > 12*time.Hour+2*time.Minute {
			return PeerReplicationResult{}, agent.VMError{Code: peerReplicationUnconfirmed}
		}
		return PeerReplicationResult{}, hostJobPending{peerReplicationCapture}
	case "failed":
		return PeerReplicationResult{}, agent.VMError{Code: status.ErrorCode}
	}
	return PeerReplicationResult{SourcePoint: *status.FilePoint, Transfer: backup.ReplicaTransferSpec{
		VMID: request.VMID, PointID: job.ID, ManifestSHA256: status.FilePoint.ManifestSHA256,
		BasePointID: request.BasePointID, BaseManifestSHA256: request.BaseManifestSHA256,
	}}, nil
}

func (s *Service) recordPeerReplicationTransfer(ctx context.Context, job Job, request preparedPeerReplication, lease string, result PeerReplicationResult, detail string) error {
	query, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return pgx.BeginFunc(query, s.db, func(tx pgx.Tx) error {
		if detail == peerReplicationTransfer && request.PlanID != "" {
			if err := lockPeerReplicationPlan(query, tx, job, request); err != nil {
				return err
			}
		}
		var organization, actor string
		err := tx.QueryRow(query, `UPDATE jobs SET phase=$3,result=$4,lease_until=now()+interval '60 seconds'
			WHERE id=$1 AND lease_token=$2 AND kind='vm.storage.replicate-peer' AND status='running'
			RETURNING organization_id::text,actor_id::text`,
			job.ID, lease, peerReplicationTransfer, result).Scan(&organization, &actor)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		allowed, err := organizationPermission(query, tx, organization, actor, ReplicatePeerDiskPermission)
		if err != nil {
			return err
		}
		if !allowed {
			return agent.VMError{Code: peerReplicationRevoked}
		}
		return event(query, tx, job.ID, "running", detail)
	})
}
