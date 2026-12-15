package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"

	"virtualization-platform/host-os"
	"virtualization-platform/storage-engine"
)

const localDatastoreJobs = "/var/lib/bbhyper/local-datastore-jobs"

type LocalDatastoreResult struct {
	Name       string                            `json:"name"`
	Filesystem *storage.LocalDatastoreFilesystem `json:"filesystem,omitempty"`
	Detached   bool                              `json:"detached,omitempty"`
}

func (result LocalDatastoreResult) Matches(id string, change storage.LocalDatastoreChange) bool {
	if result.Name != change.Name {
		return false
	}
	if change.DetachID != "" {
		return result.Detached && result.Filesystem == nil
	}
	if change.ImportID != "" {
		id = change.ImportID
	}
	return !result.Detached && result.Filesystem != nil && result.Filesystem.Valid() && result.Filesystem.UUID == id
}

type localDatastoreRecord struct {
	Change storage.LocalDatastoreChange `json:"change"`
	Result *LocalDatastoreResult        `json:"result,omitempty"`
}

func (l Linux) ListLocalDatastores(ctx context.Context, _ string, _ struct{}) (storage.LocalDatastoreInventory, error) {
	if !hostos.GuestRuntimeAllowed(hostos.InstallationRole()) {
		return storage.LocalDatastoreInventory{}, VMError{"local_datastore_unsupported"}
	}
	inventory, err := storage.ListLocalDatastores(ctx)
	if errors.Is(err, storage.ErrLocalDatastoreUnsupported) {
		return inventory, VMError{"local_datastore_unsupported"}
	}
	if err != nil {
		return inventory, VMError{"local_datastore_unavailable"}
	}
	return inventory, nil
}

func (l Linux) ChangeLocalDatastore(ctx context.Context, id string, change storage.LocalDatastoreChange) (LocalDatastoreResult, error) {
	if !ValidID(id) || !change.Valid() {
		return LocalDatastoreResult{}, VMError{"invalid_local_datastore_change"}
	}
	if !hostos.GuestRuntimeAllowed(hostos.InstallationRole()) || !storage.LocalDatastoreReady() {
		return LocalDatastoreResult{}, VMError{"local_datastore_unsupported"}
	}
	filename := filepath.Join(localDatastoreJobs, id+".json")
	record, err := loadLocalDatastoreRecord(filename, change)
	if err != nil {
		return LocalDatastoreResult{}, err
	}
	if record.Result != nil {
		if !record.Result.Matches(id, change) {
			return LocalDatastoreResult{}, VMError{"local_datastore_unconfirmed"}
		}
		return *record.Result, nil
	}

	result := LocalDatastoreResult{Name: change.Name}
	if change.DetachID != "" {
		err = storage.DetachLocalDatastore(ctx, change.Name, change.DetachID)
		result.Detached = err == nil
	} else {
		var filesystem storage.LocalDatastoreFilesystem
		plan := storage.LocalDatastorePlan{Name: change.Name, Disk: change.Disk}
		if change.ImportID == "" {
			filesystem, err = storage.CreateLocalDatastore(ctx, id, plan)
		} else {
			filesystem, err = storage.ImportLocalDatastore(ctx, id, plan, change.ImportID)
		}
		result.Filesystem = &filesystem
	}
	switch {
	case errors.Is(err, storage.ErrLocalDatastoreDiskChanged):
		return LocalDatastoreResult{}, VMError{"local_datastore_disk_changed"}
	case errors.Is(err, storage.ErrLocalDatastoreInUse):
		return LocalDatastoreResult{}, VMError{"local_datastore_in_use"}
	case err != nil || !result.Matches(id, change):
		slog.Error("local datastore change unconfirmed", "job", id, "name", change.Name, "error", err)
		return LocalDatastoreResult{}, VMError{"local_datastore_unconfirmed"}
	}
	record.Result = &result
	if err := saveOperationRecord(filename, record); err != nil {
		return LocalDatastoreResult{}, VMError{"local_datastore_unconfirmed"}
	}
	return result, nil
}

func loadLocalDatastoreRecord(filename string, change storage.LocalDatastoreChange) (localDatastoreRecord, error) {
	// A replay must prove its identity from disk, never from request defaults.
	var record localDatastoreRecord
	data, err := os.ReadFile(filename)
	if errors.Is(err, os.ErrNotExist) {
		record.Change = change
		err = saveOperationRecord(filename, record)
	} else if err == nil {
		if json.Unmarshal(data, &record) != nil || !record.Change.Valid() {
			return localDatastoreRecord{}, VMError{"local_datastore_unconfirmed"}
		}
		if record.Change != change {
			return localDatastoreRecord{}, VMError{"local_datastore_conflict"}
		}
	}
	if err != nil {
		return localDatastoreRecord{}, VMError{"local_datastore_unconfirmed"}
	}
	return record, nil
}

func (c *Client) ListLocalDatastores(ctx context.Context, agentID string) (storage.LocalDatastoreInventory, error) {
	if !ValidID(agentID) {
		return storage.LocalDatastoreInventory{}, VMError{"invalid_local_datastore_change"}
	}
	var result storage.LocalDatastoreInventory
	if err := c.jsonOperationLimit(ctx, agentID, "/v1/storage/"+agentID+"/local-datastores", struct{}{}, &result, 4*1024*1024); err != nil {
		return storage.LocalDatastoreInventory{}, err
	}
	if !result.Valid() {
		return storage.LocalDatastoreInventory{}, ErrProtocol
	}
	return result, nil
}

func (c *Client) ChangeLocalDatastore(ctx context.Context, agentID, id string, change storage.LocalDatastoreChange) (LocalDatastoreResult, error) {
	if !ValidID(agentID) || !ValidID(id) || !change.Valid() {
		return LocalDatastoreResult{}, VMError{"invalid_local_datastore_change"}
	}
	var result LocalDatastoreResult
	if err := c.jsonOperation(ctx, agentID, "/v1/storage/"+id+"/local-datastore-change", change, &result); err != nil {
		return LocalDatastoreResult{}, err
	}
	if !result.Matches(id, change) {
		return LocalDatastoreResult{}, ErrProtocol
	}
	return result, nil
}
