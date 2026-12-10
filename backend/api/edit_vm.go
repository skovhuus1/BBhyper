package api

import (
	"errors"
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/compute-engine"
	"virtualization-platform/network-engine"
)

func (s *Server) editVM(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "vms.edit")
	if !ok {
		return
	}
	var input struct {
		ID string `json:"id"`
		agent.VMEdit
		NetworkVLAN *uint16 `json:"networkVlan"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	if input.NetworkRateOnly || input.NetworkEgressKBps != nil || input.NetworkPolicyOnly || input.GuestPolicy != nil ||
		input.AdditionalNetworkAdapters != nil || input.NetworkAdapterSlot != 0 || input.NetworkHotplug != nil || input.LiveNetworkAdapter != nil ||
		input.CPUHotplugCapacity != nil || input.LiveVCPUs != nil || input.MemoryHotplugCapacityMiB != nil || input.LiveMemoryMiB != nil ||
		input.DataDiskController != nil || input.DataDiskGiB != nil || input.DataDiskStorageID != "" {
		writeError(w, http.StatusBadRequest, "invalid_vm_edit", "Use the dedicated network or hardware expansion request.")
		return
	}
	if input.MemoryTargetMiB != nil && input.NetworkVLAN != nil {
		writeError(w, http.StatusBadRequest, "invalid_vm_edit", "Submit live memory separately from network and hardware changes.")
		return
	}
	if input.MemoryTargetMiB == nil && input.NetworkVLAN == nil {
		writeError(w, http.StatusBadRequest, "invalid_vm_edit", "Provide the desired port group or zero for disconnected.")
		return
	}
	if input.NetworkVLAN != nil {
		input.VMEdit.NetworkVLAN = *input.NetworkVLAN
	}
	job, err := s.jobs.SubmitEditVM(r.Context(), user, r.PathValue("id"), input.ID,
		jobs.VMEditRequest{VMID: r.PathValue("vm"), VMEdit: input.VMEdit})
	s.writeVMEditResult(w, job, err)
}

func (s *Server) resumeVMDataDiskTransfer(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "vms.edit")
	if !ok {
		return
	}
	switch err := s.jobs.ResumeVMDataDiskTransfer(r.Context(), user, r.PathValue("id")); {
	case errors.Is(err, jobs.ErrDataDiskTransferPermission):
		writeError(w, http.StatusForbidden, "forbidden", "Permission to move VM storage is required.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "job_not_found", "The disk transfer was not found.")
	case errors.Is(err, jobs.ErrDiskChangeResume):
		writeError(w, http.StatusConflict, "vm_data_disk_transfer_resume_unavailable", "The disk transfer is not awaiting recovery.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "vm_power_busy", "The VM already has an active operation.")
	case err != nil:
		s.internalError(w, "resume VM data disk transfer", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) resumeVMDataDiskRemoval(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "vms.edit")
	if !ok {
		return
	}
	switch err := s.jobs.ResumeVMDataDiskRemoval(r.Context(), user, r.PathValue("id")); {
	case errors.Is(err, jobs.ErrDeleteDiskPermission):
		writeError(w, http.StatusForbidden, "forbidden", "Permission to delete VM disks is required.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "job_not_found", "The disk removal was not found.")
	case errors.Is(err, jobs.ErrDiskChangeResume):
		writeError(w, http.StatusConflict, "vm_data_disk_remove_resume_unavailable", "The disk removal is not awaiting recovery.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "vm_power_busy", "The VM already has an active operation.")
	case err != nil:
		s.internalError(w, "resume VM data disk removal", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) editVMAdditionalNetworkAdapters(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "vms.edit")
	if !ok {
		return
	}
	var input struct {
		ID       string                               `json:"id"`
		Revision string                               `json:"revision"`
		Adapters *compute.VMAdditionalNetworkAdapters `json:"adapters"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	if input.Adapters == nil {
		s.writeVMEditResult(w, jobs.Job{}, jobs.ErrInvalid)
		return
	}
	job, err := s.jobs.SubmitEditVM(r.Context(), user, r.PathValue("id"), input.ID,
		jobs.VMEditRequest{VMID: r.PathValue("vm"), VMEdit: agent.VMEdit{
			Revision: input.Revision, AdditionalNetworkAdapters: input.Adapters,
		}})
	s.writeVMEditResult(w, job, err)
}

func (s *Server) editVMNetworkHotplug(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "vms.edit")
	if !ok {
		return
	}
	var input struct {
		ID       string          `json:"id"`
		Revision string          `json:"revision"`
		Enabled  *bool           `json:"enabled"`
		Adapter  *network.VMPort `json:"adapter"`
	}
	if !decodeBody(w, r, &input, 2048) {
		return
	}
	if (input.Enabled == nil) == (input.Adapter == nil) {
		s.writeVMEditResult(w, jobs.Job{}, jobs.ErrInvalid)
		return
	}
	job, err := s.jobs.SubmitEditVM(r.Context(), user, r.PathValue("id"), input.ID,
		jobs.VMEditRequest{VMID: r.PathValue("vm"), VMEdit: agent.VMEdit{
			Revision: input.Revision, NetworkHotplug: input.Enabled, LiveNetworkAdapter: input.Adapter,
		}})
	s.writeVMEditResult(w, job, err)
}

func (s *Server) editVMCPUHotplug(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "vms.edit")
	if !ok {
		return
	}
	var input struct {
		ID       string `json:"id"`
		Revision string `json:"revision"`
		Capacity *uint  `json:"capacity"`
		VCPUs    *uint  `json:"vcpus"`
	}
	if !decodeBody(w, r, &input, 1024) {
		return
	}
	if (input.Capacity == nil) == (input.VCPUs == nil) {
		s.writeVMEditResult(w, jobs.Job{}, jobs.ErrInvalid)
		return
	}
	job, err := s.jobs.SubmitEditVM(r.Context(), user, r.PathValue("id"), input.ID,
		jobs.VMEditRequest{VMID: r.PathValue("vm"), VMEdit: agent.VMEdit{
			Revision: input.Revision, CPUHotplugCapacity: input.Capacity, LiveVCPUs: input.VCPUs,
		}})
	s.writeVMEditResult(w, job, err)
}

func (s *Server) editVMMemoryHotplug(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "vms.edit")
	if !ok {
		return
	}
	var input struct {
		ID          string  `json:"id"`
		Revision    string  `json:"revision"`
		CapacityMiB *uint64 `json:"capacityMiB"`
		MemoryMiB   *uint64 `json:"memoryMiB"`
	}
	if !decodeBody(w, r, &input, 1024) {
		return
	}
	if (input.CapacityMiB == nil) == (input.MemoryMiB == nil) {
		s.writeVMEditResult(w, jobs.Job{}, jobs.ErrInvalid)
		return
	}
	job, err := s.jobs.SubmitEditVM(r.Context(), user, r.PathValue("id"), input.ID,
		jobs.VMEditRequest{VMID: r.PathValue("vm"), VMEdit: agent.VMEdit{
			Revision: input.Revision, MemoryHotplugCapacityMiB: input.CapacityMiB, LiveMemoryMiB: input.MemoryMiB,
		}})
	s.writeVMEditResult(w, job, err)
}

func (s *Server) editVMNetworkRate(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.NetworkRatePermission)
	if !ok {
		return
	}
	var input struct {
		ID       string  `json:"id"`
		Revision string  `json:"revision"`
		Slot     uint8   `json:"slot,omitempty"`
		Rate     *uint32 `json:"networkEgressKBps"`
	}
	if !decodeBody(w, r, &input, 1024) {
		return
	}
	job, err := s.jobs.SubmitEditVM(r.Context(), user, r.PathValue("id"), input.ID,
		jobs.VMEditRequest{VMID: r.PathValue("vm"), VMEdit: agent.VMEdit{
			Revision: input.Revision, NetworkAdapterSlot: input.Slot, NetworkRateOnly: true, NetworkEgressKBps: input.Rate,
		}})
	s.writeVMEditResult(w, job, err)
}

func (s *Server) editVMDataDisks(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "vms.edit")
	if !ok {
		return
	}
	var input struct {
		ID         string                          `json:"id"`
		Revision   string                          `json:"revision"`
		Controller *bool                           `json:"controller"`
		DiskGiB    *uint64                         `json:"diskGiB"`
		StorageID  string                          `json:"storageId,omitempty"`
		Connection *agent.VMDataDiskConnectionEdit `json:"connection,omitempty"`
		Transfer   *compute.VMDataDiskTransfer     `json:"transfer,omitempty"`
		Removal    *compute.VMDataDiskRemoval      `json:"removal,omitempty"`
	}
	if !decodeBody(w, r, &input, 1024) {
		return
	}
	edit := agent.VMEdit{
		Revision: input.Revision, DataDiskController: input.Controller, DataDiskGiB: input.DiskGiB,
		DataDiskStorageID: input.StorageID, DataDiskConnection: input.Connection,
		DataDiskTransfer: input.Transfer, DataDiskRemoval: input.Removal,
	}
	if input.Controller == nil && input.DiskGiB == nil && input.Connection == nil && input.Transfer == nil && input.Removal == nil ||
		!edit.Valid(r.PathValue("vm")) {
		s.writeVMEditResult(w, jobs.Job{}, jobs.ErrInvalid)
		return
	}
	job, err := s.jobs.SubmitEditVM(r.Context(), user, r.PathValue("id"), input.ID,
		jobs.VMEditRequest{VMID: r.PathValue("vm"), VMEdit: edit})
	s.writeVMEditResult(w, job, err)
}

func (s *Server) editVMNetworkPolicy(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.NetworkRatePermission)
	if !ok {
		return
	}
	var input struct {
		ID       string               `json:"id"`
		Revision string               `json:"revision"`
		Slot     uint8                `json:"slot,omitempty"`
		Policy   *network.GuestPolicy `json:"guestPolicy"`
	}
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	if input.Policy == nil || !input.Policy.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_vm_guest_policy", "Check the allowed IP addresses and the traffic rules.")
		return
	}
	job, err := s.jobs.SubmitEditVM(r.Context(), user, r.PathValue("id"), input.ID,
		jobs.VMEditRequest{VMID: r.PathValue("vm"), VMEdit: agent.VMEdit{
			Revision: input.Revision, NetworkAdapterSlot: input.Slot, NetworkPolicyOnly: true, GuestPolicy: input.Policy,
		}})
	s.writeVMEditResult(w, job, err)
}

func (s *Server) writeVMEditResult(w http.ResponseWriter, job jobs.Job, err error) {
	var vmError agent.VMError
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_vm_edit", "Check the requested VM configuration and revision.")
	case errors.Is(err, jobs.ErrNetworkRatePermission):
		writeError(w, http.StatusForbidden, "forbidden", "Permission to manage VM networks is required.")
	case errors.Is(err, jobs.ErrDataDiskPermission):
		writeError(w, http.StatusForbidden, "forbidden", "Permission to allocate VM disk capacity is required.")
	case errors.Is(err, jobs.ErrDataDiskTransferPermission):
		writeError(w, http.StatusForbidden, "forbidden", "Permission to move VM storage is required.")
	case errors.Is(err, jobs.ErrDeleteDiskPermission):
		writeError(w, http.StatusForbidden, "forbidden", "Permission to delete VM disks is required.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "vm_not_found", "The VM was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "vm_job_conflict", "The operation identifier is already in use.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "vm_power_busy", "The VM already has an active operation.")
	case errors.Is(err, jobs.ErrVMAmbiguous):
		writeError(w, http.StatusConflict, "vm_power_ambiguous", "Select the specific host for this VM.")
	case errors.Is(err, jobs.ErrPowerUnavailable):
		writeError(w, http.StatusConflict, "vm_edit_unavailable", "The host cannot change the VM configuration.")
	case errors.As(err, &vmError) && vmError.Code == "vm_guest_agent_unsupported":
		writeError(w, http.StatusConflict, vmError.Code, "The selected host does not support the guest-agent channel.")
	case errors.As(err, &vmError) && nestedVirtualizationError(vmError.Code):
		writeError(w, http.StatusConflict, vmError.Code, "The host cannot expose hardware virtualization to this VM.")
	case errors.As(err, &vmError) && vmError.Code == "vm_memory_balloon_unavailable":
		writeError(w, http.StatusConflict, vmError.Code, "The selected host does not support dynamic VM memory.")
	case errors.As(err, &vmError) && vmError.Code == "vm_data_disk_storage_unavailable":
		writeError(w, http.StatusConflict, vmError.Code, "The selected storage for the data disk is unavailable.")
	case errors.As(err, &vmError) && vmError.Code == "vm_storage_policy_missing":
		writeError(w, http.StatusNotFound, vmError.Code, "The storage policy is unavailable.")
	case errors.As(err, &vmError) && vmError.Code == "vm_storage_policy_changed":
		writeError(w, http.StatusConflict, vmError.Code, "The selected storage policy was updated. Refresh it before changing the VM.")
	case errors.As(err, &vmError) && (vmError.Code == "vm_storage_policy_mismatch" ||
		vmError.Code == "vm_disk_capacity" || vmError.Code == "vm_zfs_pool_unavailable"):
		writeError(w, http.StatusConflict, vmError.Code, "The current OpenZFS pool does not meet the requirements for this change.")
	case err != nil:
		s.internalError(w, "queue VM configuration change", err)
	default:
		w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
		writeJSON(w, http.StatusAccepted, job)
	}
}
