package jobs

import (
	"context"
	"strings"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
)

const EditVM = "vm.edit"

type VMEditRequest struct {
	VMID string `json:"vmId"`
	agent.VMEdit
}

func (s *Service) SubmitEditVM(ctx context.Context, actor auth.User, hostID, id string, input VMEditRequest) (Job, error) {
	input.Name = strings.TrimSpace(input.Name)
	if !agent.ValidID(id) || (hostID != "" && !agent.ValidID(hostID)) || !input.Valid(input.VMID) {
		return Job{}, ErrInvalid
	}
	return s.submitVMChange(ctx, actor, hostID, id, input.VMID, EditVM, "vmEdit", input)
}

func (s *Service) runEditVM(ctx context.Context, job Job, input VMEditRequest) (agent.VMEditResult, error) {
	work, cancel := context.WithTimeout(ctx, 44*time.Second)
	defer cancel()
	return s.editVM(work, job.OrganizationID, job.HostID, input.VMID,
		agent.VMEditInput{OperationID: job.ID, VMEdit: input.VMEdit})
}
