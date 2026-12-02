package jobs

import (
	"context"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
)

const SetVMDiskLimits = "vm.disk.limits"
const SetVMDiskLimitsPermission = "vms.disk.limits"

type DiskLimitsRequest struct {
	VMID string `json:"vmId"`
	agent.DiskLimitsChange
}

func (s *Service) SubmitDiskLimits(ctx context.Context, actor auth.User, hostID, id string, input DiskLimitsRequest) (Job, error) {
	if !agent.ValidID(id) || !agent.ValidID(input.VMID) || (hostID != "" && !agent.ValidID(hostID)) || !input.Valid() {
		return Job{}, ErrInvalid
	}
	return s.submitVMChange(ctx, actor, hostID, id, input.VMID, SetVMDiskLimits, "vmDiskLimits", input)
}

func (s *Service) ResumeDiskLimits(ctx context.Context, actor auth.User, id string) error {
	return s.resumeDiskChange(ctx, actor, id, SetVMDiskLimits)
}

func (s *Service) runDiskLimits(ctx context.Context, job Job, input DiskLimitsRequest) (agent.DiskLimitsResult, error) {
	work, cancel := context.WithTimeout(ctx, 44*time.Second)
	defer cancel()
	return s.setVMDiskLimits(work, job.OrganizationID, job.HostID, input.VMID,
		agent.DiskLimitsInput{OperationID: job.ID, DiskLimitsChange: input.DiskLimitsChange})
}
