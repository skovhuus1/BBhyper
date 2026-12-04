package jobs

import (
	"context"
	"encoding/json"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backup-engine"
)

const CreateBackup = "backup.create"
const CreateBackupPermission = "backups.create"
const backupCreateOnHost = "backup_create_on_host"

func (s *Service) SubmitBackupCreation(ctx context.Context, actor auth.User, host, id string, input backup.CreationRequest) (Job, error) {
	if !agent.ValidID(host) || !agent.ValidID(id) || !input.Valid() {
		return Job{}, ErrInvalid
	}
	return s.submitVMChange(ctx, actor, host, id, input.VMID, CreateBackup, "vmBackup", input)
}

func (s *Service) BackupCreationHistory(ctx context.Context, org, host, repository string) ([]Job, error) {
	if !agent.ValidID(host) || !backup.ValidID(repository) {
		return nil, ErrInvalid
	}
	return s.backupHistory(ctx, org, host, CreateBackup, repository, "", nil)
}

func (s *Service) runBackupCreation(ctx context.Context, job Job) (*backup.CreationReceipt, error) {
	var input backup.CreationRequest
	if err := json.Unmarshal(job.Request, &input); err != nil || !input.Valid() {
		return nil, agent.VMError{Code: "invalid_backup_creation"}
	}
	if s.createBackup == nil {
		return nil, agent.VMError{Code: "backup_create_unavailable"}
	}
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	status, err := s.createBackup(work, job.OrganizationID, job.HostID, job.ID, input)
	if err != nil {
		return nil, err
	}
	if !status.Valid(job.ID, input) {
		return nil, agent.ErrProtocol
	}
	switch status.State {
	case "pending":
		if job.StartedAt != nil && time.Since(*job.StartedAt) > 12*time.Hour+2*time.Minute {
			return nil, agent.VMError{Code: "backup_create_timeout"}
		}
		return nil, hostJobPending{backupCreateOnHost}
	case "failed":
		return nil, agent.VMError{Code: status.ErrorCode}
	default:
		return status.Receipt, nil
	}
}
