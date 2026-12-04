package agent

import (
	"context"
	"errors"
	"net/http"
	"time"

	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
)

type BackupTapeQuery struct {
	SetID  string `json:"setId,omitempty"`
	Offset int    `json:"offset,omitempty"`
}

func (input BackupTapeQuery) Valid() bool {
	if input.SetID == "" {
		return input.Offset == 0
	}
	return ValidID(input.SetID) && input.Offset >= 0 && input.Offset <= 32767
}

type BackupTapeInventory struct {
	Drives   []backup.TapeDrive      `json:"drives,omitempty"`
	Changers []backup.TapeChanger    `json:"changers,omitempty"`
	Catalog  *backup.TapeCatalogPage `json:"catalog,omitempty"`
}

func (l Linux) BackupTapeInventory(ctx context.Context, _ string, query BackupTapeQuery) (BackupTapeInventory, error) {
	if query.SetID == "" {
		drives, err := backup.ListTapeDrives(ctx)
		if err != nil {
			return BackupTapeInventory{}, VMError{"backup_tape_drive_unavailable"}
		}
		changers, err := backup.ListTapeChangers()
		if err != nil {
			return BackupTapeInventory{}, VMError{"backup_tape_drive_unavailable"}
		}
		return BackupTapeInventory{Drives: drives, Changers: changers}, nil
	}
	page, err := backup.OpenTapeCatalogPage(query.SetID, query.Offset, 25)
	if err != nil {
		return BackupTapeInventory{}, VMError{"backup_tape_media"}
	}
	return BackupTapeInventory{Catalog: &page}, nil
}

func (l Linux) RegisterTapeRepository(ctx context.Context, _ string, input backup.TapeRepositoryRegistration) (struct{}, error) {
	err := backup.RegisterTapeRepository(ctx, input)
	switch {
	case errors.Is(err, backup.ErrTapeDriveUnavailable):
		return struct{}{}, VMError{"backup_tape_drive_unavailable"}
	case errors.Is(err, backup.ErrBusy):
		return struct{}{}, VMError{"backup_tape_busy"}
	case err != nil:
		return struct{}{}, VMError{"backup_tape_registration_failed"}
	default:
		return struct{}{}, nil
	}
}

func (l Linux) RunBackupTape(ctx context.Context, id string, input backup.TapeVolumeCommand) (backup.TapeVolumeStatus, error) {
	result, err := compute.DispatchBackupTape(ctx, id, input)
	switch {
	case errors.Is(err, compute.ErrBackupJobConflict):
		err = VMError{"backup_tape_conflict"}
	case errors.Is(err, compute.ErrBackupJobUnavailable):
		err = VMError{"backup_tape_unavailable"}
	}
	return result, err
}

func backupTapeInventoryHandler(agentID string, read func(context.Context, string, BackupTapeQuery) (BackupTapeInventory, error)) http.HandlerFunc {
	handler := boundedOperationHandler(agentID, make(chan struct{}, 2), "invalid_backup_tape", read,
		func(id string, input BackupTapeQuery) bool { return id == agentID && input.Valid() }, 15*time.Second, 4096)
	return requireRepositorySetupController(handler, "backup_tape_unavailable")
}

func registerTapeRepositoryHandler(agentID string, register func(context.Context, string, backup.TapeRepositoryRegistration) (struct{}, error)) http.HandlerFunc {
	handler := boundedOperationHandler(agentID, make(chan struct{}, 1), "invalid_backup_tape", register,
		func(id string, input backup.TapeRepositoryRegistration) bool { return id == agentID && input.Valid() }, 15*time.Second, 4096)
	return requireRepositorySetupController(handler, "backup_tape_unavailable")
}

func backupTapeJobHandler(agentID string, run func(context.Context, string, backup.TapeVolumeCommand) (backup.TapeVolumeStatus, error)) http.HandlerFunc {
	return backupOperationHandler(agentID, "invalid_backup_tape", "backup_tape_unavailable", run, backup.TapeVolumeCommand.Valid)
}

func (c *Client) BackupTapeInventory(ctx context.Context, agentID string, query BackupTapeQuery) (BackupTapeInventory, error) {
	var result BackupTapeInventory
	if !ValidID(agentID) || !query.Valid() {
		return result, ErrProtocol
	}
	err := c.jsonOperationLimit(ctx, agentID, "/v1/backup-tape-inventory/"+agentID, query, &result, 2<<20)
	if err == nil && (query.SetID != "") != (result.Catalog != nil) {
		return BackupTapeInventory{}, ErrProtocol
	}
	return result, err
}

func (c *Client) RegisterTapeRepository(ctx context.Context, agentID string, input backup.TapeRepositoryRegistration) error {
	if !ValidID(agentID) || !input.Valid() {
		return ErrProtocol
	}
	return c.jsonOperation(ctx, agentID, "/v1/backup-tape-register/"+agentID, input, &struct{}{})
}

func (c *Client) RunBackupTape(ctx context.Context, agentID, jobID string, input backup.TapeVolumeCommand) (backup.TapeVolumeStatus, error) {
	var result backup.TapeVolumeStatus
	if !ValidID(agentID) || !ValidID(jobID) || !input.Valid() {
		return result, ErrProtocol
	}
	err := c.jsonOperation(ctx, agentID, "/v1/backup-tape-job/"+jobID, input, &result)
	if err == nil && !result.Valid(input) {
		return backup.TapeVolumeStatus{}, ErrProtocol
	}
	return result, err
}
