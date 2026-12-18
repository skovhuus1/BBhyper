package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
)

const FilesystemSnapshotRestore = "vm.filesystem.restore"
const filesystemRestoreOnHost = "filesystem_restore_on_host"
const filesystemRestoreUnconfirmed = "snapshot_restore_unconfirmed"
const filesystemRestorePermission = "snapshot_restore_permission"

type FilesystemSnapshotRestoreInput struct {
	ReplaceVMID    string `json:"replaceVmId,omitempty"`
	ConfirmName    string `json:"confirmName,omitempty"`
	ID             string `json:"id"`
	SourceRevision string `json:"sourceRevision"`
	Name           string `json:"name"`
}

func (s *Service) SubmitFilesystemSnapshotRestore(ctx context.Context, actor auth.User, host, generation string, input FilesystemSnapshotRestoreInput) (Job, error) {
	if !agent.ValidID(host) || !agent.ValidID(generation) || !agent.ValidID(input.ID) || !compute.ValidMediaDigest(input.SourceRevision) {
		return Job{}, ErrInvalid
	}
	replacing := input.ReplaceVMID != ""
	if replacing && (!actor.Can(RestoreBackupPermission) || !actor.Can(DeleteDiskPermission)) {
		return Job{}, ErrFilesystemSnapshotPermission
	}
	if (replacing && (!agent.ValidID(input.ReplaceVMID) || input.ConfirmName == "" || input.Name != input.ConfirmName)) || (!replacing && input.ConfirmName != "") {
		return Job{}, ErrInvalid
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		allowed, err := organizationPermission(ctx, tx, actor.OrganizationID, actor.ID, RestoreBackupPermission)
		if err != nil {
			return err
		}
		if allowed && replacing {
			allowed, err = organizationPermission(ctx, tx, actor.OrganizationID, actor.ID, DeleteDiskPermission)
			if err != nil {
				return err
			}
		}
		if !allowed {
			return ErrFilesystemSnapshotPermission
		}
		if err := requireHost(ctx, tx, actor.OrganizationID, host); err != nil {
			return err
		}
		if err := lockVMStorageRequest(ctx, tx, input.ID); err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `SELECT `+columns+` FROM jobs WHERE organization_id=$1 AND id=$2`, actor.OrganizationID, input.ID).Scan(job.destinations()...)
		if err == nil {
			var saved compute.FilesystemSnapshotRestoreRequest
			if job.HostID != host || job.Kind != FilesystemSnapshotRestore || job.ActorID != actor.ID ||
				json.Unmarshal(job.Request, &saved) != nil || !saved.Valid() || saved.OperationID() != input.ID ||
				(saved.ReplaceOperationID != "") != replacing || (replacing && saved.VMID != input.ReplaceVMID) ||
				saved.GenerationID != generation || saved.SourceRevision != input.SourceRevision || saved.Name != input.Name {
				return ErrConflict
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		captured, err := filesystemSnapshotCapture(ctx, tx, actor.OrganizationID, host, generation)
		if err != nil {
			return err
		}
		request := compute.FilesystemSnapshotRestoreRequest{SourceVMID: captured.VMID, SourceRevision: input.SourceRevision,
			GenerationID: generation, VMID: input.ID, Name: input.Name}
		if replacing {
			if captured.VMID != input.ReplaceVMID {
				return ErrInvalid
			}
			request.ReplaceOperationID = input.ID
			request.VMID = captured.VMID
			if err := requireBackupReplacement(ctx, tx, actor.OrganizationID, host, backup.RestoreRequest{VMID: captured.VMID, ReplaceRevision: input.SourceRevision, ConfirmName: input.ConfirmName}); err != nil {
				return err
			}
		}
		if !request.Valid() {
			return ErrInvalid
		}
		if err := requireFilesystemRestoreSource(ctx, tx, actor.OrganizationID, host, request); err != nil {
			return err
		}
		job, err = enqueueVMChange(ctx, tx, actor, host, request.OperationID(), request.SourceVMID, FilesystemSnapshotRestore, request)
		return err
	})
	return job, err
}

func filesystemSnapshotCapture(ctx context.Context, tx pgx.Tx, org, host, generation string) (compute.FilesystemSnapshotReceipt, error) {
	var requestBytes, receiptBytes []byte
	err := tx.QueryRow(ctx, `SELECT request,result FROM jobs WHERE organization_id=$1 AND host_id=$2 AND id=$3
		AND kind=$4 AND status='completed'`, org, host, generation, FilesystemSnapshot).Scan(&requestBytes, &receiptBytes)
	if errors.Is(err, pgx.ErrNoRows) {
		return compute.FilesystemSnapshotReceipt{}, ErrNotFound
	}
	if err != nil {
		return compute.FilesystemSnapshotReceipt{}, err
	}
	return decodeFilesystemSnapshotCapture(generation, requestBytes, receiptBytes)
}

func decodeFilesystemSnapshotCapture(generation string, requestBytes, receiptBytes []byte) (compute.FilesystemSnapshotReceipt, error) {
	var request compute.FilesystemSnapshotRequest
	var receipt compute.FilesystemSnapshotReceipt
	status := compute.FilesystemSnapshotStatus{State: "completed", Receipt: &receipt}
	if json.Unmarshal(requestBytes, &request) != nil || !request.Valid() ||
		json.Unmarshal(receiptBytes, &receipt) != nil || !status.Valid(generation, request) {
		return compute.FilesystemSnapshotReceipt{}, ErrNotFound
	}
	return receipt, nil
}

func requireFilesystemRestoreSource(ctx context.Context, tx pgx.Tx, org, host string, request compute.FilesystemSnapshotRestoreRequest) error {
	var available, compatible, stopped, occupied bool
	var revision string
	err := tx.QueryRow(ctx, `SELECT h.status='reachable' AND h.capabilities @> '{"vmFilesystemSnapshotRestore":true}' AND r.observation_valid
        AND ($3::text<>$4::text OR h.capabilities @> '{"vmFilesystemSnapshotReplace":true}'),
		COALESCE(r.observed_state->>'systemDiskZfsPoolGuid','')=''
			AND COALESCE(r.observed_state->'dataDisks','[]'::jsonb) IN ('[]'::jsonb,'null'::jsonb),
		COALESCE(r.observed_state->>'status'='stopped',false),COALESCE(r.observed_state->>'configurationRevision',''),
		EXISTS(SELECT 1 FROM host_resources target WHERE target.host_id=h.id AND target.kind='vm' AND target.external_id=$4 AND target.present)
		FROM host_connections h JOIN host_resources r ON r.host_id=h.id
		WHERE h.organization_id=$1 AND h.id=$2 AND r.kind='vm' AND r.external_id=$3 AND r.present FOR UPDATE OF r`,
		org, host, request.SourceVMID, request.VMID).Scan(&available, &compatible, &stopped, &revision, &occupied)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return agent.VMError{Code: "snapshot_restore_source_missing"}
	case err != nil:
		return err
	case !available || !compatible:
		return agent.VMError{Code: "snapshot_restore_unavailable"}
	case revision != request.SourceRevision:
		return agent.VMError{Code: "snapshot_restore_source_changed"}
	case !stopped:
		return agent.VMError{Code: "snapshot_restore_source_running"}
	case occupied && request.ReplaceOperationID == "":
		return ErrConflict
	}
	return nil
}

func (s *Service) FilesystemSnapshotRestores(ctx context.Context, org, host, generation, jobID string) ([]Job, error) {
	if !agent.ValidID(host) || !agent.ValidID(generation) || jobID != "" && !agent.ValidID(jobID) {
		return nil, ErrInvalid
	}
	var history []Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := filesystemSnapshotCapture(ctx, tx, org, host, generation); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+columns+` FROM jobs WHERE organization_id=$1 AND host_id=$2 AND kind=$3
			AND request->>'generationId'=$4 AND ($5::text='' OR id=NULLIF($5::text,'')::uuid)
			ORDER BY created_at DESC,id LIMIT 25`, org, host, FilesystemSnapshotRestore, generation, jobID)
		if err != nil {
			return err
		}
		history, err = pgx.AppendRows(make([]Job, 0), rows, func(row pgx.CollectableRow) (Job, error) {
			var job Job
			err := row.Scan(job.destinations()...)
			return job, err
		})
		return err
	})
	return history, err
}

func (s *Service) runFilesystemSnapshotRestore(ctx context.Context, job Job, lease string) (*compute.FilesystemSnapshotRestoreReceipt, error) {
	var request compute.FilesystemSnapshotRestoreRequest
	if json.Unmarshal(job.Request, &request) != nil || !request.Valid() || request.OperationID() != job.ID {
		return nil, agent.VMError{Code: "invalid_snapshot_restore"}
	}
	if s.snapshotRestore == nil {
		return nil, agent.VMError{Code: "snapshot_restore_unavailable"}
	}
	if job.Phase != filesystemRestoreOnHost {
		if err := s.authorizeFilesystemRestoreDispatch(ctx, job, lease, request.ReplaceOperationID != ""); err != nil {
			return nil, err
		}
	}
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	status, err := s.snapshotRestore(work, job.OrganizationID, job.HostID, request)
	if err != nil {
		return nil, err
	}
	if !status.Valid(request) {
		return nil, agent.ErrProtocol
	}
	switch status.State {
	case "pending":
		if job.StartedAt != nil && time.Since(*job.StartedAt) > 12*time.Hour+2*time.Minute {
			return nil, agent.VMError{Code: filesystemRestoreUnconfirmed}
		}
		if status.Progress != nil {
			if err := s.saveProgress(work, job.ID, lease, status.Progress); err != nil {
				return nil, err
			}
		}
		return nil, hostJobPending{filesystemRestoreOnHost}
	case "failed":
		return nil, agent.VMError{Code: status.ErrorCode}
	default:
		return status.Receipt, nil
	}
}

// Record permission and handoff before the first RPC so that a worker restart
// can reconcile an authorized operation after an interrupted response.
func (s *Service) authorizeFilesystemRestoreDispatch(ctx context.Context, job Job, lease string, replacing bool) error {
	record, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return pgx.BeginFunc(record, s.db, func(tx pgx.Tx) error {
		allowed, err := organizationPermission(record, tx, job.OrganizationID, job.ActorID, RestoreBackupPermission)
		if err != nil {
			return err
		}
		if allowed && replacing {
			allowed, err = organizationPermission(record, tx, job.OrganizationID, job.ActorID, DeleteDiskPermission)
			if err != nil {
				return err
			}
		}
		if !allowed {
			return agent.VMError{Code: filesystemRestorePermission}
		}
		change, err := tx.Exec(record, `UPDATE jobs SET phase=$3,lease_until=now()+interval '60 seconds'
			WHERE id=$1 AND lease_token=$2 AND status='running' AND lease_until>now()`, job.ID, lease, filesystemRestoreOnHost)
		if err != nil {
			return err
		}
		if change.RowsAffected() != 1 {
			return ErrConflict
		}
		return nil
	})
}

func (s *Service) ResumeFilesystemSnapshotRestore(ctx context.Context, actor auth.User, id string) error {
	allowed, err := organizationPermission(ctx, s.db, actor.OrganizationID, actor.ID, RestoreBackupPermission)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrFilesystemSnapshotPermission
	}
	detail, err := s.Get(ctx, actor.OrganizationID, id)
	if err != nil {
		return err
	}
	var request compute.FilesystemSnapshotRestoreRequest
	if detail.Kind != FilesystemSnapshotRestore || json.Unmarshal(detail.Request, &request) != nil || !request.Valid() {
		return ErrNotFound
	}
	if request.ReplaceOperationID != "" {
		allowed, err = organizationPermission(ctx, s.db, actor.OrganizationID, actor.ID, DeleteDiskPermission)
		if err != nil {
			return err
		}
		if !allowed || !actor.Can(DeleteDiskPermission) {
			return ErrFilesystemSnapshotPermission
		}
	}
	return s.resumeRecoverableHostJob(ctx, actor, id, FilesystemSnapshotRestore, "", ErrConflict)
}
