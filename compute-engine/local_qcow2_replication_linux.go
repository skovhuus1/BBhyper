package compute

import (
	"context"
	"encoding/json"
	"errors"
	"os"

	"virtualization-platform/backup-engine"
)

var ErrReplicaSourceFilesystem = errors.New("select a datastore on a different filesystem from every source VM disk")

type LocalQCOW2ReplicaResult struct {
	backup.RecoveryPoint
	ChunkSourceBytes  uint64 `json:"chunkSourceBytes"`
	ChunkWrittenBytes uint64 `json:"chunkWrittenBytes"`
	Reused            bool   `json:"reused"`
}

// ReplicateLocalQCOW2 publishes a new immutable generation of a stopped VM.
// The operation ID is safe to retry after an interrupted response.
func ReplicateLocalQCOW2(ctx context.Context, vmID, replicaID, storeID, operationID string) (LocalQCOW2ReplicaResult, error) {
	return replicateLocalQCOW2Revision(ctx, vmID, replicaID, storeID, operationID, "", false)
}

func ReplicateLiveLocalQCOW2(ctx context.Context, vmID, replicaID, storeID, operationID string) (LocalQCOW2ReplicaResult, error) {
	return replicateLocalQCOW2Revision(ctx, vmID, replicaID, storeID, operationID, "", true)
}

func replicateLocalQCOW2Revision(ctx context.Context, vmID, replicaID, storeID, operationID, expected string, live bool) (LocalQCOW2ReplicaResult, error) {
	if !ValidID(vmID) || !ValidID(replicaID) || !ValidID(operationID) {
		return LocalQCOW2ReplicaResult{}, backup.ErrRepository
	}
	var result LocalQCOW2ReplicaResult
	err := WithLocalReplicaLock(ctx, replicaID, func() error {
		repository, device, err := openWritableLocalQCOW2Replica(ctx, storeID, vmID, replicaID)
		if err != nil {
			return err
		}
		defer repository.Close()
		result, err = replicateLocalQCOW2(ctx, repository, device, vmID, operationID, expected, live)
		return err
	})
	return result, err
}

func openWritableLocalQCOW2Replica(ctx context.Context, storeID, vmID, replicaID string) (*backup.Repository, uint64, error) {
	repository, device, err := backup.OpenLocalDiskReplica(ctx, storeID, vmID, replicaID, false)
	if !errors.Is(err, os.ErrNotExist) {
		return repository, device, err
	}
	vm, err := Load(DefinitionsDir, vmID)
	if err != nil {
		return nil, 0, err
	}
	if vm.SystemDiskStorageID == storeID {
		return nil, 0, ErrReplicaSourceFilesystem
	}
	for _, disk := range vm.DataDisks {
		if disk.StorageID == storeID {
			return nil, 0, ErrReplicaSourceFilesystem
		}
	}
	return backup.OpenLocalDiskReplica(ctx, storeID, vmID, replicaID, true)
}

func replicateLocalQCOW2(ctx context.Context, repository *backup.Repository, device uint64, vmID, operationID, expected string, live bool) (LocalQCOW2ReplicaResult, error) {
	stage, err := repository.BeginWithContext(ctx, operationID)
	if errors.Is(err, os.ErrExist) {
		point, err := repository.OpenPoint(operationID)
		if err != nil {
			return LocalQCOW2ReplicaResult{}, err
		}
		defer point.Close()
		if point.Manifest.VMID != vmID || point.Manifest.ChunkedDisk == nil {
			return LocalQCOW2ReplicaResult{}, backup.ErrIntegrity
		}
		if expected != "" {
			var saved Definition
			if json.Unmarshal(point.Manifest.Definition, &saved) != nil || saved.Revision() != expected ||
				point.Manifest.LiveReplica != live {
				return LocalQCOW2ReplicaResult{}, ErrBackupSourceChanged
			}
		}
		if err := point.Verify(ctx); err != nil {
			return LocalQCOW2ReplicaResult{}, err
		}
		return LocalQCOW2ReplicaResult{RecoveryPoint: point.RecoveryPoint, Reused: true}, nil
	}
	if err != nil {
		return LocalQCOW2ReplicaResult{}, err
	}
	defer stage.Close()
	if !backupCBTAvailable() {
		return LocalQCOW2ReplicaResult{}, errBackupChunkedUnavailable
	}
	if live {
		point, err := captureLiveLocalQCOW2(ctx, repository, stage, device, vmID, operationID, expected)
		if err != nil {
			return LocalQCOW2ReplicaResult{}, err
		}
		read, written := stage.ChunkTransferBytes()
		return LocalQCOW2ReplicaResult{RecoveryPoint: point, ChunkSourceBytes: read, ChunkWrittenBytes: written}, nil
	}
	checkSource := func(source *backupSource) error {
		if uint64(source.disk.info.Dev) == device {
			return ErrReplicaSourceFilesystem
		}
		for _, file := range source.files {
			if backup.ValidDataDiskName(file.name) && uint64(file.info.Dev) == device {
				return ErrReplicaSourceFilesystem
			}
		}
		return CheckVMOwnership(ctx, source.vm)
	}
	point, err := backupChunkedVM(ctx, repository, stage, vmID, operationID, DefinitionsDir, "/var/lib", expected, checkSource)
	if err != nil {
		return LocalQCOW2ReplicaResult{}, err
	}
	read, written := stage.ChunkTransferBytes()
	return LocalQCOW2ReplicaResult{RecoveryPoint: point, ChunkSourceBytes: read, ChunkWrittenBytes: written}, nil
}

func syncLocalQCOW2Replica(ctx context.Context, spec LocalReplicationSpec) (LocalQCOW2ReplicaPoint, error) {
	result, err := replicateLocalQCOW2Revision(ctx, spec.VMID, spec.ReplicaID, spec.DestinationStoreID, spec.OperationID, spec.Revision, spec.Live)
	if err != nil {
		return LocalQCOW2ReplicaPoint{}, err
	}
	point := LocalQCOW2ReplicaPoint{OperationID: spec.OperationID, ReplicaID: spec.ReplicaID,
		DestinationStoreID: spec.DestinationStoreID, ManifestSHA256: result.SHA256, CapturedAt: result.Manifest.CreatedAt,
		ChunkSourceBytes: result.ChunkSourceBytes, ChunkWrittenBytes: result.ChunkWrittenBytes,
		Live: result.Manifest.LiveReplica, Reused: result.Reused}
	if result.Manifest.ChunkedDisk.Mode == backup.IncrementalDiskBackup {
		point.IncrementalDisks++
	} else {
		point.FullDisks++
	}
	for _, entry := range result.Manifest.Files {
		if backup.ValidDataDiskName(entry.Name) {
			point.FullDisks++
		}
	}
	for _, disk := range result.Manifest.ChunkedDataDisks {
		if disk.Mode == backup.IncrementalDiskBackup {
			point.IncrementalDisks++
		} else {
			point.FullDisks++
		}
	}
	return point, nil
}

// RestoreLocalQCOW2ReplicaDisk materializes an image from the exact selected
// generation. Restoring to a new file does not register or start a guest.
func RestoreLocalQCOW2ReplicaDisk(ctx context.Context, repository *backup.Repository, vmID, operationID, digest, diskID, target string) (DiskConversion, error) {
	point, err := repository.OpenPoint(operationID)
	if err != nil {
		return DiskConversion{}, err
	}
	defer point.Close()
	if point.Manifest.VMID != vmID || point.Manifest.ChunkedDisk == nil || point.SHA256 != digest {
		return DiskConversion{}, backup.ErrIntegrity
	}
	return RestoreBackupDisk(ctx, point, diskID, target)
}
