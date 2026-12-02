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

var ErrDiskResizeResume = errors.New("the disk resize is not awaiting recovery")

type DiskResizeRequest struct {
	VMID string `json:"vmId"`
	agent.DiskResize
}

func (s *Service) SubmitDiskResize(ctx context.Context, actor auth.User, hostID, id string, input DiskResizeRequest) (Job, error) {
	if !agent.ValidID(id) || !agent.ValidID(input.VMID) || (hostID != "" && !agent.ValidID(hostID)) || !input.Valid() {
		return Job{}, ErrInvalid
	}
	return s.submitVMChange(ctx, actor, hostID, id, input.VMID, ResizeVMDisk, "vmDiskResize", input)
}

func (s *Service) ResumeDiskResize(ctx context.Context, actor auth.User, id string) error {
	if !agent.ValidID(id) {
		return ErrNotFound
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var status string
		err := tx.QueryRow(ctx, `SELECT status FROM jobs WHERE id=$1 AND organization_id=$2 AND kind=$3 FOR UPDATE`,
			id, actor.OrganizationID, ResizeVMDisk).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if status != "recovery_required" {
			return ErrDiskResizeResume
		}
		_, err = tx.Exec(ctx, `UPDATE jobs SET status='queued',error_code='',attempts=0,finished_at=NULL,available_at=now() WHERE id=$1`, id)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.ConstraintName == "jobs_active_vm_change" {
			return ErrPowerBusy
		}
		if err != nil {
			return err
		}
		if err := event(ctx, tx, id, "queued", ""); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,'vm.disk.resize.resume','queued')`, actor.OrganizationID, actor.ID, id)
		return err
	})
}

func (s *Service) runDiskResize(ctx context.Context, job Job, input DiskResizeRequest) (agent.DiskResizeResult, error) {
	work, cancel := context.WithTimeout(ctx, 44*time.Second)
	defer cancel()
	return s.resizeVMDisk(work, job.OrganizationID, job.HostID, input.VMID,
		agent.DiskResizeInput{OperationID: job.ID, DiskResize: input.DiskResize})
}
