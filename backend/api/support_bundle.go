package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"virtualization-platform/backend/inventory"
)

func (s *Server) downloadHostSupportBundle(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "hosts.support.download")
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	host := r.PathValue("id")
	archive, err := s.inventory.HostSupportBundle(ctx, user.OrganizationID, host)
	switch {
	case errors.Is(err, inventory.ErrInput), errors.Is(err, inventory.ErrNotFound):
		writeError(w, http.StatusNotFound, "host_not_found", "The host was not found.")
		return
	case err != nil:
		s.internalError(w, "generate host support bundle", err)
		return
	}
	if _, err := s.db.Exec(ctx, `INSERT INTO audit_logs (organization_id, actor_id, subject_id, action, result)
		VALUES ($1, $2, $3, 'host.support.download', 'success')`, user.OrganizationID, user.ID, host); err != nil {
		s.internalError(w, "audit host support bundle", err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="BBHyper-support-`+host+`.zip"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.Itoa(len(archive)))
	_, _ = w.Write(archive)
}
