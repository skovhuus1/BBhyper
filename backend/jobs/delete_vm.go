package jobs

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
)

const DeleteVM = "vm.delete"
const DeleteDiskPermission = "vms.delete.disk"

var ErrDeleteDiskPermission = errors.New("the actor cannot delete VM disks")
var ErrDeleteResume = errors.New("the VM deletion is not awaiting recovery")

type VMDeleteRequest struct {
	VMID string `json:"vmId"`
	agent.VMDelete
}

func (s *Service) SubmitDeleteVM(ctx context.Context, actor auth.User, hostID, id string, input VMDeleteRequest) (Job, error) {
	if !agent.ValidID(id) || !agent.ValidID(input.VMID) || (hostID != "" && !agent.ValidID(hostID)) || !input.Valid() {
		return Job{}, ErrInvalid
	}
	if input.DiskPolicy == "delete" && !actor.Can(DeleteDiskPermission) {
		return Job{}, ErrDeleteDiskPermission
	}
	return s.submitVMChange(ctx, actor, hostID, id, input.VMID, DeleteVM, "vmDelete", input)
}

func (s *Service) ResumeDeleteVM(ctx context.Context, actor auth.User, id string) error {
	if !agent.ValidID(id) {
		return ErrNotFound
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var mode, status string
		err := tx.QueryRow(ctx, `SELECT request->>'diskPolicy',status FROM jobs
			WHERE id=$1 AND organization_id=$2 AND kind=$3 FOR UPDATE`, id, actor.OrganizationID, DeleteVM).Scan(&mode, &status)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if mode == "delete" && !actor.Can(DeleteDiskPermission) {
			return ErrDeleteDiskPermission
		}
		if status != "recovery_required" {
			return ErrDeleteResume
		}
		_, err = tx.Exec(ctx, `UPDATE jobs SET status='queued',error_code='',attempts=0,finished_at=NULL,available_at=now() WHERE id=$1`, id)
		if err != nil {
			return err
		}
		if err := event(ctx, tx, id, "queued", ""); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,'vm.delete.resume','queued')`, actor.OrganizationID, actor.ID, id)
		return err
	})
}

func (s *Service) runDeleteVM(ctx context.Context, job Job, input VMDeleteRequest) (agent.VMDeleteResult, error) {
	work, cancel := context.WithTimeout(ctx, 44*time.Second)
	defer cancel()
	return s.deleteVM(work, job.OrganizationID, job.HostID, input.VMID, agent.VMDeleteInput{OperationID: job.ID, VMDelete: input.VMDelete})
}

func completeVMDeletion(ctx context.Context, tx pgx.Tx, job Job, deleted agent.VMDeleteResult) error {
	if _, err := tx.Exec(ctx, `UPDATE host_resources SET present=false,observation_valid=false
		WHERE host_id=$1 AND kind='vm' AND external_id=$2`, job.HostID, deleted.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE address_reservations SET vm_id=NULL WHERE organization_id=$1 AND host_id=$2 AND vm_id=$3`, job.OrganizationID, job.HostID, deleted.ID); err != nil {
		return err
	}
	if deleted.TemporaryISO != nil {
		return registerISOCleanup(ctx, tx, job.ID, deleted.ID, *deleted.TemporaryISO)
	}
	return nil
}
