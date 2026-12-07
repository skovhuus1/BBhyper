package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"virtualization-platform/compute-engine"
)

const (
	RecoveryDiskBrowseTimeout = 4 * time.Minute
	recoveryFileResultLimit   = 1 << 20
)

func (l Linux) BrowseRecoveryDisk(ctx context.Context, _ string, query compute.RecoveryDiskFileQuery) (compute.RecoveryDiskFilePage, error) {
	input, err := json.Marshal(query)
	if err != nil {
		return compute.RecoveryDiskFilePage{}, err
	}
	sandbox := &systemServiceSandbox{privateTmp: true, cacheDirectory: compute.GuestRecoveryCacheDirectory, stopOnCancel: true,
		resultLimit: recoveryFileResultLimit}
	output, reason, err := runLocalSystemService(ctx, defaultNodeUpdateTransactions, input,
		RecoveryDiskBrowseTimeout-4*time.Second, sandbox, "/usr/lib/bbhyper/bbhyper-compute", "recovery-browse")
	if err != nil {
		slog.Warn("Cannot browse recovery disk", "error", err, "detail", reason)
		return compute.RecoveryDiskFilePage{}, VMError{"recovery_disk_files_unavailable"}
	}
	var result compute.RecoveryDiskFileWorkerResult
	if json.Unmarshal(output, &result) == nil {
		if result.Page != nil && result.ErrorCode == "" && result.Page.ValidFor(query) {
			return *result.Page, nil
		}
		if result.Page == nil {
			switch result.ErrorCode {
			case "recovery_disk_analysis_changed", "recovery_disk_files_format", "backup_catalog_integrity",
				"backup_catalog_missing", "backup_repository_unavailable", "backup_data_disk_missing", "backup_file_preparation_expired":
				return compute.RecoveryDiskFilePage{}, VMError{result.ErrorCode}
			}
		}
	}
	return compute.RecoveryDiskFilePage{}, VMError{"recovery_disk_files_unavailable"}
}

func recoveryDiskBrowseHandler(agentID string,
	browse func(context.Context, string, compute.RecoveryDiskFileQuery) (compute.RecoveryDiskFilePage, error),
) http.HandlerFunc {
	handler := timedOperationHandler(agentID, make(chan struct{}, 1), "invalid_recovery_disk_files", browse,
		func(id string, query compute.RecoveryDiskFileQuery) bool { return id == agentID && query.Valid() }, RecoveryDiskBrowseTimeout)
	return func(w http.ResponseWriter, r *http.Request) {
		if !verifiedControllerTLS(r) {
			writeVM(w, http.StatusForbidden, VMError{"recovery_disk_files_unavailable"})
			return
		}
		handler(w, r)
	}
}

func (c *Client) BrowseRecoveryDisk(ctx context.Context, agentID string, query compute.RecoveryDiskFileQuery) (compute.RecoveryDiskFilePage, error) {
	var page compute.RecoveryDiskFilePage
	if !ValidID(agentID) || !query.Valid() {
		return page, ErrProtocol
	}
	ctx, cancel := context.WithTimeout(ctx, RecoveryDiskBrowseTimeout+2*time.Second)
	defer cancel()
	route := "/recovery-disk-files"
	if query.Backup != nil {
		route = "/backup-point-files"
	}
	request, err := c.operationRequest(ctx, agentID, "/v1/storage/"+agentID+route, query)
	if err != nil {
		return page, err
	}
	client := c.longClient(RecoveryDiskBrowseTimeout)
	defer client.CloseIdleConnections()
	err = requestJSON(client, request, &page, recoveryFileResultLimit)
	if err == nil && !page.ValidFor(query) {
		return compute.RecoveryDiskFilePage{}, ErrProtocol
	}
	return page, err
}
