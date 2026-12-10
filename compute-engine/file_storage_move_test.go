package compute

import (
	"testing"

	"virtualization-platform/storage-engine"
)

func TestFileStorageMoveMatchesTheRequestedDiskAndDatastore(t *testing.T) {
	vm, operation, source, target, disk := NewID(), NewID(), NewID(), NewID(), NewID()
	revision := Definition{ID: vm}.Revision()
	spec := StorageMoveSpec{VMID: vm, Live: true, StorageMoveInput: StorageMoveInput{
		OperationID: operation, Revision: revision, DestinationStorageID: target, DataDiskID: disk,
	}}
	if !spec.Valid(operation) {
		t.Fatal("valid live data disk move request rejected")
	}
	result := StorageMoveStatus{State: "completed", Move: StorageMoveReceipt{
		OperationID: operation, PreviousRevision: revision, SourceReleased: true,
		FileMove: FileStorageMove{DataDiskID: disk, SourceStorageID: source, DestinationStorageID: target, Live: true},
	}}
	if !result.Valid(spec) {
		t.Fatal("valid live data disk move receipt rejected")
	}
	for name, different := range map[string]func(*StorageMoveSpec){
		"another disk":      func(s *StorageMoveSpec) { s.DataDiskID = NewID() },
		"another datastore": func(s *StorageMoveSpec) { s.DestinationStorageID = NewID() },
		"offline":           func(s *StorageMoveSpec) { s.Live = false },
		"system disk":       func(s *StorageMoveSpec) { s.DataDiskID = "" },
	} {
		t.Run(name, func(t *testing.T) {
			wrong := spec
			different(&wrong)
			if result.Valid(wrong) || wrong.sameMove(spec) {
				t.Fatal("move receipt accepted for a different request")
			}
		})
	}
}

func TestMixedStorageMoveMatchesOnlyTheRequestedDestination(t *testing.T) {
	id, operation, datastore := NewID(), NewID(), NewID()
	revision := Definition{ID: id}.Revision()
	volume := storage.VMVolumeRef{PoolGUID: "51", VolumeGUID: "52"}
	requirements := storage.VMStorageRequirements{VMStorageConstraints: storage.VMStorageConstraints{Media: storage.VMStorageAny}}
	for _, name := range []string{"file to volume", "volume to file"} {
		t.Run(name, func(t *testing.T) {
			input := StorageMoveInput{OperationID: operation, Revision: revision}
			receipt := StorageMoveReceipt{OperationID: operation, PreviousRevision: revision, SourceReleased: true}
			target := Definition{ID: id}
			if name == "file to volume" {
				input.DestinationPoolGUID, input.FileSource, input.Requirements = volume.PoolGUID, true, requirements
				receipt.Destination, target.ZFSVolume = volume, volume
				receipt.FileMove.SourceStorageID = datastore
			} else {
				input.DestinationStorageID = datastore
				receipt.Source, target.SystemDiskStorageID = volume, datastore
				receipt.FileMove.DestinationStorageID = datastore
			}
			spec := StorageMoveSpec{VMID: id, StorageMoveInput: input}
			status := StorageMoveStatus{State: "completed", Move: receipt}
			if !spec.Valid(operation) || !status.Valid(spec) || !receipt.matchesFileDefinition(target) {
				t.Fatalf("the requested conversion must have a valid target: %+v", receipt)
			}
			spec.Live = true
			if status.Valid(spec) {
				t.Fatal("an offline receipt cannot confirm live cutover")
			}
			target.SystemDiskStorageID, target.ZFSVolume = "", storage.VMVolumeRef{}
			if receipt.matchesFileDefinition(target) {
				t.Fatal("the target must agree with the confirmed placement")
			}
		})
	}
}
