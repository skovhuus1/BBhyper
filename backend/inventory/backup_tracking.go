package inventory

import (
	"context"
	"errors"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
)

func (s *Service) VMBackupTracking(ctx context.Context, organization, host, vm string) (compute.BackupTrackingReport, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return compute.BackupTrackingReport{}, err
	}
	defer client.Close()
	return client.VMBackupTracking(ctx, agentID, vm)
}

var ErrBackupTrackingAudit = errors.New("could not record the backup tracking reset")

func (s *Service) ResetVMBackupTracking(ctx context.Context, user auth.User, host, vm string, request compute.BackupTrackingReset) (compute.BackupTrackingReport, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, user.OrganizationID, host)
	if err != nil {
		return compute.BackupTrackingReport{}, err
	}
	defer client.Close()
	subject, action := vm, "vm.backup_tracking.reset"
	if request.DiskID != "" {
		subject, action = request.DiskID, "vm.data_disk.backup_tracking.reset"
	}
	var auditID string
	if err := s.db.QueryRow(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
		VALUES ($1,$2,$3,$4,'requested') RETURNING id::text`, user.OrganizationID, user.ID, subject, action).Scan(&auditID); err != nil {
		return compute.BackupTrackingReport{}, errors.Join(ErrBackupTrackingAudit, err)
	}
	report, err := client.ResetVMBackupTracking(ctx, agentID, vm, request)
	result := "confirmed"
	if err != nil {
		result = "unconfirmed"
		var failure agent.VMError
		if errors.As(err, &failure) {
			switch failure.Code {
			case "vm_not_found", "vm_backup_tracking_changed", "vm_backup_tracking_unsupported", "vm_backup_tracking_busy", "host_busy":
				result = "rejected"
			}
		}
	}
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if _, auditErr := s.db.Exec(auditCtx, "UPDATE audit_logs SET result=$2 WHERE id=$1", auditID, result); auditErr != nil {
		return report, errors.Join(ErrBackupTrackingAudit, auditErr)
	}
	return report, err
}
