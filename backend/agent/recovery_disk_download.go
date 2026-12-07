package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"time"

	"virtualization-platform/compute-engine"
)

const (
	RecoveryPreparationTimeout = 28 * time.Minute
	RecoveryTransferTimeout    = VMExportDownloadTimeout
)

func (l Linux) PrepareRecoveryDownload(ctx context.Context, _ string, input compute.RecoveryDownloadRequest) (compute.RecoveryDownload, error) {
	data, err := json.Marshal(input)
	if err != nil {
		return compute.RecoveryDownload{}, err
	}
	sandbox := &systemServiceSandbox{privateTmp: true, stopOnCancel: true,
		cacheDirectory: compute.GuestRecoveryCacheDirectory + " " + compute.RecoveryDownloadCacheDirectory}
	output, reason, err := runLocalSystemService(ctx, defaultNodeUpdateTransactions, data,
		RecoveryPreparationTimeout-5*time.Second, sandbox, "/usr/lib/bbhyper/bbhyper-compute", "recovery-prepare-download")
	if err != nil {
		slog.Warn("Cannot prepare recovered file", "error", err, "detail", reason)
		return compute.RecoveryDownload{}, VMError{"recovery_download_unavailable"}
	}
	var result compute.RecoveryDownloadWorkerResult
	if json.Unmarshal(output, &result) == nil {
		if result.ErrorCode == "" && result.Download != nil && result.Download.Valid() && result.Download.ID == input.ID {
			return *result.Download, nil
		}
		if result.Download == nil {
			switch result.ErrorCode {
			case "recovery_disk_analysis_changed", "recovery_disk_files_format", "recovery_download_not_regular",
				"backup_catalog_integrity", "backup_catalog_missing", "backup_repository_unavailable", "backup_data_disk_missing", "backup_file_preparation_expired":
				return compute.RecoveryDownload{}, VMError{result.ErrorCode}
			}
		}
	}
	return compute.RecoveryDownload{}, VMError{"recovery_download_unavailable"}
}

func recoveryDownloadPreparationHandler(agentID string,
	prepare func(context.Context, string, compute.RecoveryDownloadRequest) (compute.RecoveryDownload, error),
) http.HandlerFunc {
	handler := timedOperationHandler(agentID, make(chan struct{}, 1), "invalid_recovery_download", prepare,
		func(id string, input compute.RecoveryDownloadRequest) bool { return id == agentID && input.Valid() }, RecoveryPreparationTimeout)
	return func(w http.ResponseWriter, r *http.Request) {
		if !verifiedControllerTLS(r) {
			writeVM(w, http.StatusForbidden, VMError{"recovery_download_unavailable"})
			return
		}
		handler(w, r)
	}
}

func recoveryDownloadHandler(agentID string, open func(string) (*os.File, compute.RecoveryDownload, error)) http.HandlerFunc {
	slots := make(chan struct{}, 2)
	return func(w http.ResponseWriter, r *http.Request) {
		if !verifiedControllerTLS(r) {
			writeVM(w, http.StatusForbidden, VMError{"recovery_download_unavailable"})
			return
		}
		id := r.PathValue("id")
		if !ValidID(id) || r.Header.Get("X-BBHyper-Agent-ID") != agentID {
			http.NotFound(w, r)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			writeVM(w, http.StatusServiceUnavailable, VMError{"host_busy"})
			return
		}
		file, download, err := open(id)
		if errors.Is(err, os.ErrNotExist) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			writeVM(w, http.StatusServiceUnavailable, VMError{"recovery_download_unavailable"})
			return
		}
		defer file.Close()
		if !download.Valid() || download.ID != id {
			writeVM(w, http.StatusServiceUnavailable, VMError{"recovery_download_unavailable"})
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("ETag", download.ETag())
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(RecoveryTransferTimeout))
		http.ServeContent(w, r, download.Name, time.Time{}, file)
	}
}

func (c *Client) PrepareRecoveryDownload(ctx context.Context, agentID string, input compute.RecoveryDownloadRequest) (compute.RecoveryDownload, error) {
	var download compute.RecoveryDownload
	if !ValidID(agentID) || !input.Valid() {
		return download, ErrProtocol
	}
	ctx, cancel := context.WithTimeout(ctx, RecoveryPreparationTimeout+4*time.Second)
	defer cancel()
	route := "/recovery-disk-file-export"
	if input.Query.Backup != nil {
		route = "/backup-point-file-export"
	}
	request, err := c.operationRequest(ctx, agentID, "/v1/storage/"+agentID+route, input)
	if err != nil {
		return download, err
	}
	client := c.longClient(RecoveryPreparationTimeout)
	defer client.CloseIdleConnections()
	err = requestJSON(client, request, &download, 4096)
	if err == nil && (!download.Valid() || download.ID != input.ID) {
		return compute.RecoveryDownload{}, ErrProtocol
	}
	return download, err
}

func (c *Client) RecoveryDownload(r *http.Request, agentID string, download compute.RecoveryDownload) (*http.Response, error) {
	if !ValidID(agentID) || !download.Valid() || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		return nil, ErrProtocol
	}
	return c.downloadArtifact(r, agentID, "/v1/recovery-files/"+download.ID, download.Bytes, download.ETag(),
		RecoveryTransferTimeout)
}
