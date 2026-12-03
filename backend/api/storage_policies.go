package api

import (
	"errors"
	"net/http"
	"strconv"

	"virtualization-platform/backend/jobs"
)

func (s *Server) listVMStoragePolicies(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "")
	if !ok {
		return
	}
	if !user.Can("vms.create") && !user.Can("vms.edit") && !user.Can(jobs.ChangeZFSPermission) {
		writeError(w, http.StatusForbidden, "permission_denied", "The required permission is missing.")
		return
	}
	policies, err := s.jobs.ListVMStoragePolicies(r.Context(), user.OrganizationID)
	if err != nil {
		s.internalError(w, "read VM storage policies", err)
		return
	}
	writeJSON(w, http.StatusOK, policies)
}

func (s *Server) saveVMStoragePolicy(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ChangeZFSPermission)
	if !ok {
		return
	}
	var policy jobs.VMStoragePolicy
	if !decodeBody(w, r, &policy, 8*1024) {
		return
	}
	if policy.AutomaticBalancing && !user.Can(jobs.MoveVMStoragePermission) {
		writeError(w, http.StatusForbidden, "permission_denied", "The required permission is missing.")
		return
	}
	if policy.ID != r.PathValue("policy") {
		replyStoragePolicyError(w, jobs.ErrInvalid)
		return
	}
	saved, err := s.jobs.SaveVMStoragePolicy(r.Context(), user, policy)
	if replyStoragePolicyError(w, err) {
		return
	}
	if err != nil {
		s.internalError(w, "save VM storage policy", err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) archiveVMStoragePolicy(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, jobs.ChangeZFSPermission)
	if !ok {
		return
	}
	revision, err := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
	if err != nil {
		replyStoragePolicyError(w, jobs.ErrInvalid)
		return
	}
	err = s.jobs.ArchiveVMStoragePolicy(r.Context(), user, r.PathValue("policy"), revision)
	if replyStoragePolicyError(w, err) {
		return
	}
	if err != nil {
		s.internalError(w, "archive VM storage policy", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func replyStoragePolicyError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_storage_policy", "Check the storage policy name, requirements and revision.")
	case errors.Is(err, jobs.ErrConflict):
		writeError(w, http.StatusConflict, "storage_policy_conflict", "This storage policy changed or its name is already in use.")
	default:
		return false
	}
	return true
}
