package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
	"virtualization-platform/storage-engine"
)

const (
	MoveVMStorage           = "vm.storage.move"
	MoveVMStoragePermission = "vms.storage.move"
	LiveVMStoragePermission = "vms.storage.live_move"
	storageMoveOnHost       = "vm_storage_move_on_host"
	storageMovePaused       = "vm_storage_move_paused"
)

type VMStorageMoveRequest struct {
	VMID                 string `json:"vmId"`
	Revision             string `json:"revision"`
	DestinationPoolGUID  string `json:"destinationPoolGuid,omitempty"`
	DestinationStorageID string `json:"destinationStorageId,omitempty"`
	DataDiskID           string `json:"dataDiskId,omitempty"`
	FileSource           bool   `json:"fileSource,omitempty"`
	Live                 bool   `json:"live,omitempty"`
}

type preparedStorageMove struct {
	VMStorageMoveRequest
	SourcePoolGUID          string                        `json:"sourcePoolGuid,omitempty"`
	SourceStorageID         string                        `json:"sourceStorageId,omitempty"`
	DiskBytes               uint64                        `json:"diskBytes"`
	Requirements            storage.VMStorageRequirements `json:"requirements"`
	AutomaticPolicyRevision int64                         `json:"automaticPolicyRevision,omitempty"`
}

func (s *Service) SubmitVMStorageMove(ctx context.Context, actor auth.User, host, id string, input VMStorageMoveRequest) (Job, error) {
	if !agent.ValidID(host) || !agent.ValidID(id) || !agent.ValidID(input.VMID) || !compute.ValidMediaDigest(input.Revision) ||
		(input.DestinationPoolGUID != "" && !storage.ValidZFSGUID(input.DestinationPoolGUID)) ||
		(input.DestinationStorageID != "" && (!compute.ValidID(input.DestinationStorageID) || input.DestinationPoolGUID != "" || input.FileSource)) ||
		(input.FileSource && (input.DestinationPoolGUID == "" || input.DataDiskID != "")) ||
		(input.DataDiskID != "" && (!compute.ValidID(input.DataDiskID) || input.DataDiskID == input.VMID || input.DestinationStorageID == "")) {
		return Job{}, ErrInvalid
	}
	request := preparedStorageMove{VMStorageMoveRequest: input}
	capability := storageMoveCapability(input.Live)
	if input.FileSource {
		capability = "vmMixedStorageMove"
	} else if input.DestinationStorageID != "" {
		capability = "vmFileStorageMove"
	}
	return s.submitPreparedVMChange(ctx, actor, host, id, input.VMID, MoveVMStorage, capability, &request,
		func(tx pgx.Tx, target string, prior json.RawMessage) error {
			if prior != nil {
				if err := json.Unmarshal(prior, &request); err != nil {
					return err
				}
				if request.VMStorageMoveRequest != input {
					return ErrConflict
				}
				return nil
			}
			return prepareStorageMove(ctx, tx, actor.OrganizationID, target, &request)
		})
}

func storageMoveCapability(live bool) string {
	if live {
		return "vmStorageLiveMove"
	}
	return "vmStorageMove"
}

func prepareStorageMove(ctx context.Context, tx pgx.Tx, organization, host string, request *preparedStorageMove) error {
	var vm agent.Resource
	if err := tx.QueryRow(ctx, `SELECT observed_state FROM host_resources
		WHERE host_id=$1 AND kind='vm' AND external_id=$2 AND present AND observation_valid`, host, request.VMID).Scan(&vm); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if vm.ConfigurationRevision != request.Revision {
		return agent.VMError{Code: "vm_revision_changed"}
	}
	if request.Live && vm.Status != "running" {
		return agent.VMError{Code: "vm_storage_live_inactive"}
	}
	if !request.Live && vm.Status != "stopped" && vm.Status != "failed" {
		return agent.VMError{Code: "vm_storage_move_active"}
	}
	if request.FileSource || request.DestinationStorageID != "" {
		return prepareFileStorageMove(ctx, tx, host, vm, request)
	}
	if !storage.ValidZFSGUID(vm.SystemDiskZFSPoolGUID) || vm.TotalDisk == nil || *vm.TotalDisk <= 0 {
		return agent.VMError{Code: "vm_storage_move_unsupported"}
	}
	pools, err := vmStoragePools(ctx, tx, host, false)
	if err != nil {
		return err
	}
	request.SourcePoolGUID = vm.SystemDiskZFSPoolGUID
	request.DiskBytes = uint64(*vm.TotalDisk)
	if vm.StoragePolicy.Valid() {
		err := tx.QueryRow(ctx, `SELECT version.requirements FROM vm_storage_policy_revisions version
			JOIN vm_storage_policies policy ON policy.id=version.policy_id
			WHERE policy.organization_id=$1 AND policy.id=$2 AND version.revision=$3`,
			organization, vm.StoragePolicy.ID, vm.StoragePolicy.Revision).Scan(&request.Requirements)
		if errors.Is(err, pgx.ErrNoRows) {
			return agent.VMError{Code: "vm_storage_policy_changed"}
		}
		if err != nil {
			return err
		}
		if !request.Requirements.Valid() || request.Requirements.VMStorageConstraints != vm.StoragePolicy.Constraints {
			return agent.VMError{Code: "vm_storage_policy_changed"}
		}
	} else {
		source := slices.IndexFunc(pools, func(pool storage.ZFSPool) bool { return pool.GUID == request.SourcePoolGUID })
		if source < 0 || pools[source].VMPlacement == nil || pools[source].Health != "ONLINE" {
			return agent.VMError{Code: storage.VMStoragePoolUnavailable}
		}
		observed := pools[source].VMPlacement
		media := storage.VMStorageAny
		if observed.SolidState {
			media = storage.VMStorageSolidState
		}
		request.Requirements.VMStorageConstraints = storage.VMStorageConstraints{Media: media, VdevFailures: observed.VdevFailures}
	}
	if destination := request.DestinationPoolGUID; destination != "" {
		if destination == request.SourcePoolGUID {
			return ErrInvalid
		}
		if !slices.ContainsFunc(pools, func(pool storage.ZFSPool) bool { return pool.GUID == destination }) {
			return agent.VMError{Code: storage.VMStoragePoolUnavailable}
		}
		if allowed := request.Requirements.PoolGUIDs; len(allowed) != 0 && !slices.Contains(allowed, destination) {
			return agent.VMError{Code: storage.VMStoragePolicyMismatch}
		}
	}
	return nil
}

func prepareFileStorageMove(ctx context.Context, tx pgx.Tx, host string, vm agent.Resource, request *preparedStorageMove) error {
	if request.DataDiskID == "" {
		if vm.Clustered || (request.FileSource && vm.SystemDiskZFSPoolGUID != "") || vm.SystemDiskUnavailable ||
			vm.TotalDisk == nil || *vm.TotalDisk <= 0 {
			return agent.VMError{Code: "vm_storage_move_unsupported"}
		}
		request.SourceStorageID, request.DiskBytes = vm.SystemDiskStorageID, uint64(*vm.TotalDisk)
		request.SourcePoolGUID = vm.SystemDiskZFSPoolGUID
		if request.SourcePoolGUID != "" && vm.StoragePolicy.Valid() {
			return agent.VMError{Code: "vm_storage_policy_mismatch"}
		}
	} else {
		index := slices.IndexFunc(vm.DataDisks, func(disk agent.VMDataDiskResource) bool { return disk.ID == request.DataDiskID })
		if index < 0 || request.Live && (!vm.DataDisks[index].Attached || vm.DataDisks[index].Disconnected) {
			return agent.VMError{Code: "vm_storage_move_unsupported"}
		}
		disk := vm.DataDisks[index]
		request.SourceStorageID, request.DiskBytes = disk.StorageID, disk.SizeGiB<<30
	}
	if request.FileSource {
		return prepareFileToZFS(ctx, tx, host, request)
	}
	if request.SourcePoolGUID == "" && request.SourceStorageID == request.DestinationStorageID {
		return ErrInvalid
	}
	var available bool
	if err := tx.QueryRow(ctx, `SELECT COALESCE(capabilities @> jsonb_build_object(
			'vmDataStores',jsonb_build_array(jsonb_build_object('id',$2::text))), false)
			AND (NOT $3::boolean OR capabilities @> '{"vmMixedStorageMove":true}')
		FROM host_connections WHERE id=$1`, host, request.DestinationStorageID, request.SourcePoolGUID != "").Scan(&available); err != nil {
		return err
	}
	if !available {
		return agent.VMError{Code: "vm_storage_move_destination_unavailable"}
	}
	return nil
}

func prepareFileToZFS(ctx context.Context, tx pgx.Tx, host string, request *preparedStorageMove) error {
	if !storage.ValidVMVolumeSize(request.DiskBytes) {
		return agent.VMError{Code: "vm_storage_move_volume_alignment"}
	}
	pools, err := vmStoragePools(ctx, tx, host, false)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(pools, func(pool storage.ZFSPool) bool {
		return pool.GUID == request.DestinationPoolGUID && pool.Health == "ONLINE" && pool.VMVolumeAvailableBytes != nil
	}) {
		return agent.VMError{Code: storage.VMStoragePoolUnavailable}
	}
	request.Requirements.VMStorageConstraints.Media = storage.VMStorageAny
	return nil
}

type storageMoveWait struct {
	code      string
	host      bool
	canceling bool
	move      compute.StorageMoveReceipt
}

func (wait storageMoveWait) Error() string { return wait.code }

func (s *Service) runVMStorageMove(ctx context.Context, job Job) (compute.StorageMoveReceipt, error) {
	var input preparedStorageMove
	if err := json.Unmarshal(job.Request, &input); err != nil {
		return compute.StorageMoveReceipt{}, err
	}
	if s.moveVMStorage == nil {
		return compute.StorageMoveReceipt{}, agent.VMError{Code: "vm_storage_move_unavailable"}
	}
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	destination, generation, cancelRequested, err := s.bindStorageMoveRun(work, job, input)
	if err != nil {
		return compute.StorageMoveReceipt{}, err
	}
	if destination == "" && cancelRequested {
		return compute.StorageMoveReceipt{}, errStorageMoveCanceled
	}
	spec := compute.StorageMoveSpec{VMID: input.VMID, Generation: generation, Live: input.Live, Cancel: cancelRequested, StorageMoveInput: compute.StorageMoveInput{
		OperationID: job.ID, Revision: input.Revision, DestinationPoolGUID: destination, Requirements: input.Requirements,
		FileSource: input.FileSource,
	}}
	if input.DestinationStorageID != "" {
		spec.DestinationPoolGUID, spec.DestinationStorageID, spec.DataDiskID = "", destination, input.DataDiskID
	}
	status, err := s.moveVMStorage(work, job.OrganizationID, job.HostID, job.ID, spec)
	var hostError agent.VMError
	if cancelRequested && errors.As(err, &hostError) && hostError.Code == "vm_storage_live_cancel_committed" {
		if err := s.recordStorageMoveCutover(work, job.ID); err != nil {
			return compute.StorageMoveReceipt{}, err
		}
		spec.Cancel = false
		status, err = s.moveVMStorage(work, job.OrganizationID, job.HostID, job.ID, spec)
	}
	if err != nil {
		return compute.StorageMoveReceipt{}, err
	}
	if !status.Valid(spec) {
		return compute.StorageMoveReceipt{}, agent.ErrProtocol
	}
	switch status.State {
	case "pending":
		if job.StartedAt != nil && time.Since(*job.StartedAt) > 12*time.Hour+2*time.Minute {
			return compute.StorageMoveReceipt{}, storageMoveWait{code: "vm_storage_move_unknown", canceling: spec.Cancel}
		}
		return compute.StorageMoveReceipt{}, hostJobPending{storageMoveOnHost}
	case "paused":
		return compute.StorageMoveReceipt{}, storageMoveWait{code: status.ErrorCode, host: true, canceling: spec.Cancel, move: status.Move}
	case "canceled":
		return compute.StorageMoveReceipt{}, errStorageMoveCanceled
	case "failed":
		return compute.StorageMoveReceipt{}, agent.VMError{Code: status.ErrorCode}
	default:
		return status.Move, nil
	}
}

func (s *Service) bindStorageMoveRun(ctx context.Context, job Job, input preparedStorageMove) (string, uint32, bool, error) {
	var destination string
	var generation uint32
	var cancelRequested bool
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if input.Live {
			if err := tx.QueryRow(ctx, `SELECT storage_move_cancel_requested FROM jobs WHERE id=$1 FOR UPDATE`, job.ID).Scan(&cancelRequested); err != nil {
				return err
			}
			if cancelRequested {
				err := tx.QueryRow(ctx, `SELECT destination,generation FROM vm_storage_move_runs WHERE job_id=$1`, job.ID).Scan(&destination, &generation)
				if errors.Is(err, pgx.ErrNoRows) {
					return nil
				}
				return err
			}
		}
		var err error
		destination, generation, err = bindStorageMoveRun(ctx, tx, job, input)
		return err
	})
	return destination, generation, cancelRequested, err
}

func bindStorageMoveRun(ctx context.Context, tx pgx.Tx, job Job, input preparedStorageMove) (string, uint32, error) {
	var destination string
	var generation uint32
	err := tx.QueryRow(ctx, `SELECT destination,generation FROM vm_storage_move_runs WHERE job_id=$1`, job.ID).Scan(&destination, &generation)
	if !errors.Is(err, pgx.ErrNoRows) {
		return destination, generation, err
	}
	if input.AutomaticPolicyRevision != 0 {
		if err := checkAutomaticStorageMove(ctx, tx, job, input); err != nil {
			return "", 0, err
		}
	}
	destination = input.DestinationPoolGUID
	if input.DestinationStorageID != "" {
		destination = input.DestinationStorageID
	}
	if destination == "" {
		var pools []storage.ZFSPool
		if err := tx.QueryRow(ctx, `SELECT COALESCE(capabilities#>'{zfs,pools}','[]'::jsonb) FROM host_connections
			WHERE id=$1 AND organization_id=$2 AND status='reachable' AND capabilities->>($3::text)='true'`,
			job.HostID, job.OrganizationID, storageMoveCapability(input.Live)).Scan(&pools); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return "", 0, agent.VMError{Code: "host_unavailable"}
			}
			return "", 0, err
		}
		pools = slices.DeleteFunc(pools, func(pool storage.ZFSPool) bool { return pool.GUID == input.SourcePoolGUID })
		pool, code := input.Requirements.SelectPool(pools, "", input.DiskBytes)
		if code != "" {
			return "", 0, storageMoveWait{code: code}
		}
		destination = pool.GUID
	}
	if _, err := tx.Exec(ctx, `INSERT INTO vm_storage_move_runs (job_id,destination) VALUES ($1,$2)
		ON CONFLICT (job_id) DO NOTHING`, job.ID, destination); err != nil {
		return "", 0, err
	}
	err = tx.QueryRow(ctx, `SELECT destination,generation FROM vm_storage_move_runs WHERE job_id=$1`, job.ID).Scan(&destination, &generation)
	return destination, generation, err
}

func (s *Service) pauseStorageMove(ctx context.Context, job Job, lease string, wait storageMoveWait) error {
	phase := ""
	if wait.host {
		phase = storageMovePaused
	}
	var result *compute.StorageMoveReceipt
	if wait.move != (compute.StorageMoveReceipt{}) {
		result = &wait.move
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var next string
		err := tx.QueryRow(ctx, `UPDATE jobs SET
			status=CASE WHEN storage_move_cancel_requested AND NOT $6 AND $5::jsonb IS NULL THEN 'queued' ELSE 'recovery_required' END,
			phase=$3,error_code=$4,
			result=COALESCE($5::jsonb,result),
			finished_at=CASE WHEN storage_move_cancel_requested AND NOT $6 AND $5::jsonb IS NULL THEN NULL ELSE now() END,
			available_at=now(),lease_token=NULL,lease_until=NULL WHERE id=$1 AND lease_token=$2 AND status='running' RETURNING status`,
			job.ID, lease, phase, wait.code, result, wait.canceling).Scan(&next)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if wait.move != (compute.StorageMoveReceipt{}) && wait.move.SourceSealGUID != "" {
			if err := recordStorageMoveCutover(ctx, tx, job.ID); err != nil {
				return err
			}
		}
		return event(ctx, tx, job.ID, next, wait.code)
	})
}

func (s *Service) ResumeVMStorageMove(ctx context.Context, actor auth.User, id string) error {
	return s.resumeStorageMove(ctx, actor, id, false)
}

func (s *Service) ResumeLiveVMStorageMove(ctx context.Context, actor auth.User, id string) error {
	return s.resumeStorageMove(ctx, actor, id, true)
}

func (s *Service) resumeStorageMove(ctx context.Context, actor auth.User, id string, live bool) error {
	if !agent.ValidID(id) {
		return ErrNotFound
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var phase, status string
		err := tx.QueryRow(ctx, `SELECT phase,status FROM jobs WHERE id=$1 AND organization_id=$2 AND kind=$3
			AND COALESCE((request->>'live')::boolean,false)=$4 FOR UPDATE`, id, actor.OrganizationID, MoveVMStorage, live).Scan(&phase, &status)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if status != "recovery_required" {
			return ErrDiskChangeResume
		}
		if phase == storageMovePaused {
			tag, err := tx.Exec(ctx, `UPDATE vm_storage_move_runs SET generation=generation+1 WHERE job_id=$1`, id)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return ErrDiskChangeResume
			}
		}
		_, err = tx.Exec(ctx, `UPDATE jobs SET status='queued',phase='',error_code='',attempts=0,finished_at=NULL,
			started_at=NULL,available_at=now() WHERE id=$1`, id)
		var constraint *pgconn.PgError
		if errors.As(err, &constraint) && constraint.ConstraintName == "jobs_active_vm_change" {
			return ErrPowerBusy
		}
		if err != nil {
			return err
		}
		if err := event(ctx, tx, id, "queued", ""); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,'vm.storage.move.resume','queued')`, actor.OrganizationID, actor.ID, id)
		return err
	})
}
