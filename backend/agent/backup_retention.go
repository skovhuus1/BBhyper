package agent

import (
	"context"
	"errors"
	"net/http"
	"os"

	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
)

func (l Linux) PreviewBackupRetention(ctx context.Context, _ string, query backup.RetentionPreviewQuery) (backup.RetentionPreviewPage, error) {
	page, err := backup.PreviewManagedRetention(ctx, query)
	switch {
	case errors.Is(err, backup.ErrRetentionChanged):
		return page, VMError{Code: "backup_retention_changed"}
	case errors.Is(err, backup.ErrBusy):
		return page, VMError{Code: "backup_retention_busy"}
	case errors.Is(err, backup.ErrIntegrity):
		return page, VMError{Code: "backup_catalog_integrity"}
	case errors.Is(err, backup.ErrManagedRepository), errors.Is(err, backup.ErrRepository), errors.Is(err, os.ErrNotExist):
		return page, VMError{Code: "backup_repository_unavailable"}
	default:
		return page, err
	}
}

func (l Linux) RunBackupRetention(ctx context.Context, id string, input backup.RetentionRequest) (backup.RetentionStatus, error) {
	status, err := compute.DispatchBackupRetention(ctx, id, input)
	switch {
	case errors.Is(err, compute.ErrBackupJobConflict):
		err = VMError{Code: "backup_retention_conflict"}
	case errors.Is(err, compute.ErrBackupJobUnavailable):
		err = VMError{Code: "backup_retention_unavailable"}
	}
	return status, err
}

func backupRetentionPreviewHandler(agentID string, preview func(context.Context, string, backup.RetentionPreviewQuery) (backup.RetentionPreviewPage, error)) http.HandlerFunc {
	return backupOperationHandler(agentID, "invalid_backup_retention", "backup_retention_unavailable",
		preview, backup.RetentionPreviewQuery.Valid)
}

func backupRetentionHandler(agentID string, run func(context.Context, string, backup.RetentionRequest) (backup.RetentionStatus, error)) http.HandlerFunc {
	return backupOperationHandler(agentID, "invalid_backup_retention", "backup_retention_unavailable",
		run, backup.RetentionRequest.Valid)
}

func (c *Client) PreviewBackupRetention(ctx context.Context, agentID string, query backup.RetentionPreviewQuery) (backup.RetentionPreviewPage, error) {
	var page backup.RetentionPreviewPage
	if !ValidID(agentID) || !query.Valid() {
		return page, ErrProtocol
	}
	err := c.jsonOperationLimit(ctx, agentID, "/v1/backup-retention-preview/"+agentID, query, &page, 32*1024)
	if err == nil && !page.Valid(query) {
		return backup.RetentionPreviewPage{}, ErrProtocol
	}
	return page, err
}

func (c *Client) RunBackupRetention(ctx context.Context, agentID, jobID string, input backup.RetentionRequest) (backup.RetentionStatus, error) {
	var status backup.RetentionStatus
	if !ValidID(jobID) || !input.Valid() {
		return status, ErrProtocol
	}
	err := c.jsonOperation(ctx, agentID, "/v1/backup-retention/"+jobID, input, &status)
	if err == nil && !status.Valid(input) {
		return backup.RetentionStatus{}, ErrProtocol
	}
	return status, err
}
