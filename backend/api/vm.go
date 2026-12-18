package api

import (
	"errors"
	"net/http"
	"strconv"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/catalog"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/backend/media"
	"virtualization-platform/compute-engine"
)

func (s *Server) submitVM(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "vms.create")
	if !ok {
		return
	}
	var input struct {
		ID string `json:"id"`
		agent.VMRequest
		CatalogImageID string               `json:"catalogImageId,omitempty"`
		KeepISO        bool                 `json:"keepISO,omitempty"`
		Autoinstall    *jobs.UbuntuOptions  `json:"autoinstall,omitempty"`
		PeerISO        *agent.PeerISOSource `json:"peerISO,omitempty"`
		ISOURL         *media.Request       `json:"isoUrl,omitempty"`
	}
	if !decodeBody(w, r, &input, 24*1024) {
		return
	}
	var job jobs.Job
	var err error
	if input.ISOURL != nil {
		if !user.Can("media.import") {
			writeError(w, http.StatusForbidden, "forbidden", "You need permission to import installation media.")
			return
		}
		if input.CatalogImageID != "" || input.Autoinstall != nil || input.KeepISO || input.PeerISO != nil {
			err = jobs.ErrInvalid
		} else {
			if input.ISOURL.StorageID == "" {
				input.ISOURL.StorageID = input.ISOStorageID
			} else if input.ISOStorageID != "" && input.ISOURL.StorageID != input.ISOStorageID {
				s.replyISOJobs(w, nil, jobs.ErrInvalid)
				return
			}
			input.ISOStorageID = ""
			job, err = s.jobs.SubmitVMWithMedia(r.Context(), user, r.PathValue("id"), input.ID, input.VMRequest,
				jobs.ISOInput{Request: *input.ISOURL})
		}
	} else if input.PeerISO != nil {
		if input.CatalogImageID != "" || input.Autoinstall != nil || input.KeepISO {
			err = jobs.ErrInvalid
		} else {
			if input.ISOStorageID != "" && input.PeerISO.DestinationStorageID != "" && input.ISOStorageID != input.PeerISO.DestinationStorageID {
				writeError(w, http.StatusBadRequest, "invalid_iso", "Choose one destination for the ISO transfer.")
				return
			}
			if input.ISOStorageID != "" {
				input.PeerISO.DestinationStorageID = input.ISOStorageID
			}
			input.ISOStorageID = ""
			job, err = s.jobs.SubmitVMWithPeerISO(r.Context(), user, r.PathValue("id"), input.ID, input.VMRequest, *input.PeerISO)
		}
	} else if input.CatalogImageID == "" {
		if input.Autoinstall != nil {
			err = jobs.ErrUbuntuProfile
		} else if input.KeepISO {
			err = jobs.ErrInvalid
		} else {
			job, err = s.jobs.SubmitVM(r.Context(), user, r.PathValue("id"), input.ID, input.VMRequest)
		}
	} else if !media.ValidChecksum(input.CatalogImageID) {
		err = jobs.ErrInvalid
	} else {
		images, lookupErr := s.osCatalog.Resolve(r.Context(), []string{input.CatalogImageID})
		if lookupErr == nil {
			image := images[input.CatalogImageID]
			iso := catalogISO(input.ID, image, 0, !input.KeepISO)
			iso.StorageID = input.ISOStorageID
			input.ISOStorageID = ""
			if input.Autoinstall == nil {
				job, err = s.jobs.SubmitVMWithMedia(r.Context(), user, r.PathValue("id"), input.ID, input.VMRequest, iso)
			} else if image.Family != "ubuntu" || image.Series != "24.04" || image.Product != "Ubuntu Server" || image.Architecture != "amd64" {
				err = jobs.ErrUbuntuProfile
			} else {
				job, err = s.jobs.SubmitUbuntuVM(r.Context(), user, r.PathValue("id"), input.ID, input.VMRequest, iso, *input.Autoinstall)
			}
		} else {
			err = lookupErr
		}
	}
	var vmError agent.VMError
	if addressError(w, err) {
		return
	}
	var mediaError media.Error
	switch {
	case errors.Is(err, catalog.ErrImageNotFound):
		writeError(w, http.StatusNotFound, "catalog_image_missing", "The requested verified catalog image was not found.")
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_vm", "Check the VM name, CPU, memory, disk, network and ISO filename.")
	case errors.As(err, &mediaError):
		replyISOInputError(w, mediaError)
	case errors.As(err, &vmError) && (vmError.Code == "vm_network_missing" || vmError.Code == "vm_network_unavailable" || vmError.Code == "port_group_plan_changed"):
		writeError(w, http.StatusConflict, vmError.Code, "The selected guest network is unavailable on the host.")
	case errors.As(err, &vmError) && vmError.Code == "iso_peer_unavailable":
		writeError(w, http.StatusConflict, vmError.Code, "Both hosts must support a direct ISO transfer to the destination.")
	case errors.As(err, &vmError) && vmError.Code == "vm_firmware_unavailable":
		writeError(w, http.StatusConflict, vmError.Code, "The selected host does not support the requested virtual firmware.")
	case errors.As(err, &vmError) && vmError.Code == "vm_sata_unavailable":
		writeError(w, http.StatusConflict, vmError.Code, "Update the selected host to create a VM with a SATA system disk.")
	case errors.As(err, &vmError) && vmError.Code == "vm_modern_cpu_unavailable":
		writeError(w, http.StatusConflict, vmError.Code, "The selected host cannot expose SSE4.2 and POPCNT to this VM.")
	case errors.As(err, &vmError) && nestedVirtualizationError(vmError.Code):
		writeError(w, http.StatusConflict, vmError.Code, "The host cannot expose hardware virtualization to this VM.")
	case errors.As(err, &vmError) && vmError.Code == "vm_memory_balloon_unavailable":
		writeError(w, http.StatusConflict, vmError.Code, "The selected host does not support dynamic VM memory.")
	case errors.As(err, &vmError) && vmError.Code == "vm_guest_agent_unsupported":
		writeError(w, http.StatusConflict, vmError.Code, "The selected host does not support the guest-agent channel.")
	case errors.As(err, &vmError) && vmError.Code == "vm_zfs_pool_unavailable":
		writeError(w, http.StatusConflict, vmError.Code, "The selected OpenZFS pool is unavailable for new VM volumes.")
	case errors.As(err, &vmError) && vmError.Code == "vm_system_datastore_unavailable":
		writeError(w, http.StatusConflict, vmError.Code, "The selected system disk datastore is unavailable.")
	case errors.As(err, &vmError) && vmError.Code == "vm_storage_policy_mismatch":
		writeError(w, http.StatusConflict, vmError.Code, "No selected pool meets the VM storage policy.")
	case errors.As(err, &vmError) && vmError.Code == "vm_storage_policy_missing":
		writeError(w, http.StatusNotFound, vmError.Code, "The storage policy is unavailable.")
	case errors.As(err, &vmError) && vmError.Code == "vm_storage_policy_changed":
		writeError(w, http.StatusConflict, vmError.Code, "The selected storage policy was updated. Refresh it before creating the VM.")
	case errors.As(err, &vmError) && vmError.Code == "vm_disk_capacity":
		writeError(w, http.StatusConflict, vmError.Code, "The selected pool cannot reserve the requested system disk capacity.")
	case errors.As(err, &vmError) && vmError.Code == "iso_library_hidden":
		replyISOLibraryError(w, vmError)
	case errors.Is(err, jobs.ErrUbuntuProfile):
		writeError(w, http.StatusBadRequest, "vm_autoinstall_profile", "Check the Ubuntu Server profile and minimum hardware requirements.")
	case errors.Is(err, jobs.ErrUbuntuUnavailable):
		writeError(w, http.StatusConflict, "vm_autoinstall_unavailable", "The host does not support Ubuntu Autoinstall.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The host was not found.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "vm_job_conflict", "The operation identifier is already in use.")
	case err != nil:
		s.internalError(w, "queue VM creation", err)
	default:
		w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
		writeJSON(w, http.StatusAccepted, job)
	}
}

func nestedVirtualizationError(code string) bool {
	switch code {
	case "vm_nested_unavailable", "vm_nested_kvm_unavailable", "vm_nested_cpu_unavailable", "vm_nested_module_disabled":
		return true
	default:
		return false
	}
}

func (s *Server) finishInstallation(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "vms.install.finish")
	if !ok {
		return
	}
	var input struct {
		ID        string                `json:"id"`
		Media     compute.ISOAttachment `json:"media"`
		Confirmed bool                  `json:"confirmed"`
		KeepISO   bool                  `json:"keepISO,omitempty"`
	}
	if !decodeBody(w, r, &input, 24*1024) {
		return
	}
	if !input.Confirmed {
		writeError(w, http.StatusBadRequest, "invalid_installation", "Confirm that the operating system is installed before ejecting the ISO.")
		return
	}
	job, err := s.jobs.SubmitFinishInstallation(r.Context(), user, r.PathValue("id"), input.ID, r.PathValue("vm"),
		agent.FinishInstallationInput{ISOAttachment: input.Media, KeepISO: input.KeepISO})
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_installation", "Check the VM and its attached installation medium.")
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "vm_not_found", "The virtual machine was not found on this host.")
	case errors.Is(err, jobs.ErrPowerBusy):
		writeError(w, http.StatusConflict, "vm_power_busy", "The VM already has an active operation.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "vm_job_conflict", "The operation identifier is already in use.")
	case err != nil:
		s.internalError(w, "queue installation completion", err)
	default:
		w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
		writeJSON(w, http.StatusAccepted, job)
	}
}

func (s *Server) listJobs(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "tasks.read")
	if !ok {
		return
	}
	if q := r.URL.Query(); q.Get("view") == "dashboard" {
		if q.Has("scope") || q.Has("page") || q.Has("target") || q.Has("prefix") {
			page, err := strconv.Atoi(q.Get("page"))
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid_dashboard", "Invalid dashboard page.")
				return
			}
			data, err := s.jobs.JobDashboard(r.Context(), user.OrganizationID, q.Get("scope"), q.Get("target"), q.Get("prefix"), page)
			switch {
			case errors.Is(err, jobs.ErrInvalid):
				writeError(w, http.StatusBadRequest, "invalid_dashboard", "Invalid dashboard filter.")
			case err != nil:
				s.internalError(w, "load job reviews", err)
			default:
				writeJSON(w, http.StatusOK, data)
			}
			return
		}
		data, err := s.jobs.Dashboard(r.Context(), user.OrganizationID)
		if err != nil {
			s.internalError(w, "load job reviews", err)
			return
		}
		writeJSON(w, http.StatusOK, data)
		return
	}
	if q := r.URL.Query(); q.Get("view") == "history" {
		page, err := s.jobs.History(r.Context(), user.OrganizationID, q.Get("before"), q.Get("status"))
		switch {
		case errors.Is(err, jobs.ErrInvalid):
			writeError(w, http.StatusBadRequest, "invalid_job_history", "Invalid job cursor or status.")
		case err != nil:
			s.internalError(w, "read job history", err)
		default:
			writeJSON(w, http.StatusOK, page)
		}
		return
	}
	data, err := s.jobs.List(r.Context(), user.OrganizationID)
	if err != nil {
		s.internalError(w, "list VM jobs", err)
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *Server) getJob(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "tasks.read")
	if !ok {
		return
	}
	job, err := s.jobs.Get(r.Context(), user.OrganizationID, r.PathValue("id"))
	switch {
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "job_not_found", "The job was not found.")
	case err != nil:
		s.internalError(w, "read VM job", err)
	default:
		writeJSON(w, http.StatusOK, job)
	}
}

func (s *Server) runningJobCount(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "tasks.read")
	if !ok {
		return
	}
	count, err := s.jobs.Counts(r.Context(), user.OrganizationID)
	if err != nil {
		s.internalError(w, "count running jobs", err)
		return
	}
	writeJSON(w, http.StatusOK, count)
}
