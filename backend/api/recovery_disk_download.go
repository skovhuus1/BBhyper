package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
)

const recoveryDownloadLifetime = 30 * time.Minute

type recoveryDownloadGrant struct {
	Host     string                   `json:"host"`
	Download compute.RecoveryDownload `json:"download"`
}

func recoveryGrantKey(user auth.User, session, id string) string {
	return fmt.Sprintf("bbhyper:recovery-download:%x:%s", sha256.Sum256([]byte(user.OrganizationID+"\x00"+user.ID+"\x00"+session)), id)
}

func (s *Server) prepareRecoveryDownload(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "backups.restore")
	if !ok {
		return
	}
	query, ok := readRecoveryFileQuery(w, r)
	if !ok {
		return
	}
	host := r.PathValue("id")
	input := compute.RecoveryDownloadRequest{ID: compute.NewID(), Query: query}
	if !agent.ValidID(host) || !input.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_recovery_download", "Select a regular guest file from the recovery source.")
		return
	}
	if !s.authorizeBackupFileStage(w, r, user, host, query) {
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(agent.RecoveryPreparationTimeout + 10*time.Second))
	download, err := s.inventory.PrepareRecoveryDownload(r.Context(), user.OrganizationID, host, input)
	if err != nil {
		writeRecoveryPreparationError(w, err, query.Backup != nil)
		return
	}
	grant := recoveryDownloadGrant{Host: host, Download: download}
	data, err := json.Marshal(grant)
	if err != nil {
		s.internalError(w, "encode recovery download grant", err)
		return
	}
	key := recoveryGrantKey(user, s.sessionToken(r), download.ID)
	if err := s.redis.Set(r.Context(), key, data, recoveryDownloadLifetime).Err(); err != nil {
		s.internalError(w, "store recovery download grant", err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, struct {
		compute.RecoveryDownload
		ExpiresAt time.Time `json:"expiresAt"`
	}{download, time.Now().Add(recoveryDownloadLifetime).UTC()})
}

func writeRecoveryPreparationError(w http.ResponseWriter, err error, fromBackup bool) {
	var failure agent.VMError
	if errors.As(err, &failure) {
		if fromBackup && writeBackupFileError(w, failure.Code) {
			return
		}
		switch failure.Code {
		case "host_not_found":
			writeError(w, http.StatusNotFound, failure.Code, "The host was not found.")
			return
		case "recovery_disk_analysis_changed", "recovery_disk_files_format", "recovery_download_not_regular":
			writeError(w, http.StatusConflict, failure.Code, "The selected guest file could not be recovered.")
			return
		case "host_busy":
			writeError(w, http.StatusServiceUnavailable, failure.Code, "The host is preparing another file.")
			return
		}
	}
	var response *agent.HTTPError
	if errors.As(err, &response) && response.Status == http.StatusNotFound {
		if fromBackup {
			writeError(w, http.StatusConflict, "backup_file_recovery_unsupported", "The agent does not support recovering files from backups.")
			return
		}
		writeError(w, http.StatusConflict, "recovery_download_unsupported", "The host agent does not support recovered file downloads.")
		return
	}
	writeError(w, http.StatusServiceUnavailable, "recovery_download_unavailable", "The host could not prepare the recovered file.")
}

func (s *Server) downloadRecoveryFile(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "backups.restore")
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	id := r.PathValue("id")
	if !compute.ValidID(id) {
		writeError(w, http.StatusNotFound, "recovery_download_missing", "The download is unavailable.")
		return
	}
	key := recoveryGrantKey(user, s.sessionToken(r), id)
	data, err := s.redis.Get(r.Context(), key).Bytes()
	if errors.Is(err, redis.Nil) {
		writeError(w, http.StatusNotFound, "recovery_download_missing", "The download is unavailable.")
		return
	}
	if err != nil {
		s.internalError(w, "read recovery download grant", err)
		return
	}
	var grant recoveryDownloadGrant
	if json.Unmarshal(data, &grant) != nil || !agent.ValidID(grant.Host) || !grant.Download.Valid() || grant.Download.ID != id {
		writeError(w, http.StatusNotFound, "recovery_download_missing", "The download is unavailable.")
		return
	}
	if strings.Contains(r.Header.Get("Range"), ",") {
		writeError(w, http.StatusRequestedRangeNotSatisfiable, "recovery_download_range", "Request one byte range at a time.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), agent.RecoveryTransferTimeout)
	defer cancel()
	response, err := s.inventory.RecoveryDownload(r.WithContext(ctx), user.OrganizationID, grant.Host, grant.Download)
	if err != nil {
		var failure agent.VMError
		var node *agent.HTTPError
		if errors.As(err, &failure) && failure.Code == "host_not_found" ||
			errors.As(err, &node) && node.Status == http.StatusNotFound {
			writeError(w, http.StatusGone, "recovery_download_missing", "The recovered file is no longer available.")
		} else {
			writeError(w, http.StatusServiceUnavailable, "recovery_download_unavailable", "The recovered file could not be opened on its host.")
		}
		return
	}
	defer response.Body.Close()
	for _, field := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag"} {
		if value := response.Header.Get(field); value != "" {
			w.Header().Set(field, value)
		}
	}
	w.Header().Set("X-Accel-Buffering", "no")
	if response.StatusCode == http.StatusOK || response.StatusCode == http.StatusPartialContent {
		header := mime.FormatMediaType("attachment", map[string]string{"filename": grant.Download.Name})
		w.Header().Set("Content-Disposition", header)
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(agent.RecoveryTransferTimeout))
	w.WriteHeader(response.StatusCode)
	if r.Method == http.MethodGet && response.StatusCode != http.StatusNotModified {
		_, _ = io.Copy(w, response.Body)
	}
}
