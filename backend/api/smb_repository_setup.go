package api

import (
	"net/http"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backup-engine"
)

func (s *Server) testSMBConnection(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.authorize(w, r, backupRepositoryManagePermission)
	if !ok {
		return
	}
	var input backup.SMBConnectionRequest
	defer input.Clear()
	if !decodeBody(w, r, &input, backup.SMBConnectionRequestLimit) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !input.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_backup_smb_connection", "Provide a valid SMB server, share, protocol version and credentials.")
		return
	}
	result, err := s.inventory.TestSMBConnection(r.Context(), user.OrganizationID, host, input)
	writeMountedSetupResult(w, "smb", result, err)
}

func (s *Server) registerSMBRepository(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.authorize(w, r, backupRepositoryManagePermission)
	if !ok {
		return
	}
	var input backup.SMBRegistrationRequest
	defer input.Clear()
	if !decodeBody(w, r, &input, backup.SMBConnectionRequestLimit) {
		return
	}
	host := r.PathValue("id")
	if !agent.ValidID(host) || !input.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_backup_smb_registration", "Provide an SMB connection, repository name and recovery identity.")
		return
	}
	result, err := s.inventory.RegisterSMBRepository(r.Context(), user.OrganizationID, host, input)
	writeMountedSetupResult(w, "smb", result, err)
}
