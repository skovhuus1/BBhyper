package jobs

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
)

const ResizeVMDisk = "vm.disk.resize"
const ResizeVMDiskPermission = "vms.disk.resize"

var ErrDiskChangeResume = errors.New("the disk operation is not awaiting recovery")

type DiskResizeRequest struct {
	VMID string `json:"vmId"`
	agent.DiskResize
}

func (s *Service) SubmitDiskResize(ctx context.Context, actor auth.User, hostID, id string, input DiskResizeRequest) (Job, error) {
	if !agent.ValidID(id) || !agent.ValidID(input.VMID) || (hostID != "" && !agent.ValidID(hostID)) || !input.Valid() ||
		input.DataDiskID == input.VMID {
		return Job{}, ErrInvalid
	}
	capability := "vmDiskResize"
	if input.DataDiskID != "" {
		capability = "vmDataDiskResize"
	}
	return s.submitVMChange(ctx, actor, hostID, id, input.VMID, ResizeVMDisk, capability, input)
}

func (s *Service) ResumeDiskResize(ctx context.Context, actor auth.User, id string) error {
	return s.resumeDiskChange(ctx, actor, id, ResizeVMDisk)
}

func (s *Service) resumeDiskChange(ctx context.Context, actor auth.User, id, kind string) error {
	return s.resumeScopedDiskChange(ctx, actor, id, kind, "")
}

func (s *Service) resumeScopedDiskChange(ctx context.Context, actor auth.User, id, kind, editField string) error {
	if !agent.ValidID(id) {
		return ErrNotFound
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var status string
		var fromExport, fromRecovery bool
		err := tx.QueryRow(ctx, `SELECT status,kind='vm.import' AND request->'source'->'export' IS NOT NULL,
			kind='vm.import' AND request->'source'->'recovery' IS NOT NULL
			FROM jobs WHERE id=$1 AND organization_id=$2 AND kind=$3
			AND (kind<>'vm.edit' OR request ? $4::text) FOR UPDATE`,
			id, actor.OrganizationID, kind, editField).Scan(&status, &fromExport, &fromRecovery)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if fromExport && !actor.Can(ExportVMPermission) {
			return ErrVMImportExportPermission
		}
		if fromRecovery && !actor.Can(RestoreBackupPermission) {
			return ErrVMRecoveryPermission
		}
		if status != "recovery_required" {
			return ErrDiskChangeResume
		}
		_, err = tx.Exec(ctx, `UPDATE jobs SET status='queued',error_code='',attempts=0,finished_at=NULL,available_at=now(),
			started_at=CASE WHEN kind IN ('vm.import','vm.export','vm.storage.replicate','vm.storage.replicate-peer','vm.replica.check','vm.replica.network-check') THEN NULL ELSE started_at END WHERE id=$1`, id)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && (pgErr.ConstraintName == "jobs_active_vm_change" || pgErr.ConstraintName == "jobs_active_peer_replica_target") {
			return ErrPowerBusy
		}
		if err != nil {
			return err
		}
		if err := event(ctx, tx, id, "queued", ""); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,$4,'queued')`, actor.OrganizationID, actor.ID, id, kind+".resume")
		return err
	})
}

func (s *Service) runDiskResize(ctx context.Context, job Job, input DiskResizeRequest) (agent.DiskResizeResult, error) {
	work, cancel := context.WithTimeout(ctx, 44*time.Second)
	defer cancel()
	return s.resizeVMDisk(work, job.OrganizationID, job.HostID, input.VMID,
		agent.DiskResizeInput{OperationID: job.ID, DiskResize: input.DiskResize})
}
