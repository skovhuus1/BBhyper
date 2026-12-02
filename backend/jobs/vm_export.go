package jobs

import (
	"context"
	"encoding/json"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
)

const (
	ExportVM           = "vm.export"
	ExportVMPermission = "vms.export"
	vmExportOnHost     = "vm_export_on_host"
)

func (s *Service) SubmitVMExport(ctx context.Context, actor auth.User, host, id string, input compute.VMExportSpec) (Job, error) {
	if !agent.ValidID(host) || !agent.ValidID(id) || !input.Valid() {
		return Job{}, ErrInvalid
	}
	return s.submitVMChange(ctx, actor, host, id, input.VMID, ExportVM, "vmExport", input)
}

func (s *Service) ResumeVMExport(ctx context.Context, actor auth.User, id string) error {
	return s.resumeDiskChange(ctx, actor, id, ExportVM)
}

func (s *Service) runVMExport(ctx context.Context, job Job) (compute.VMExportArtifact, error) {
	var input compute.VMExportSpec
	if err := json.Unmarshal(job.Request, &input); err != nil {
		return compute.VMExportArtifact{}, err
	}
	if s.exportVM == nil {
		return compute.VMExportArtifact{}, agent.VMError{Code: "vm_export_unavailable"}
	}
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	status, err := s.exportVM(work, job.OrganizationID, job.HostID, job.ID, input)
	if err != nil {
		return compute.VMExportArtifact{}, err
	}
	if !status.Valid() {
		return compute.VMExportArtifact{}, agent.ErrProtocol
	}
	switch status.State {
	case "pending":
		if job.StartedAt != nil && time.Since(*job.StartedAt) > 12*time.Hour+2*time.Minute {
			return compute.VMExportArtifact{}, agent.VMError{Code: "vm_export_unknown"}
		}
		return compute.VMExportArtifact{}, vmTransferPending{vmExportOnHost}
	case "failed":
		return compute.VMExportArtifact{}, agent.VMError{Code: status.ErrorCode}
	default:
		return status.Artifact, nil
	}
}
