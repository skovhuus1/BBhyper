//go:build linux

package compute

import (
	"errors"
	"testing"

	"virtualization-platform/storage-engine"
)

func TestLiveStorageMoveCancellationAndCutoverAreExclusive(t *testing.T) {
	for _, scenario := range []struct {
		name        string
		cancelFirst bool
	}{{"cancel-first", true}, {"cutover-first", false}} {
		t.Run(scenario.name, func(t *testing.T) {
			ctx := t.Context()
			definitions, jobDir := t.TempDir(), t.TempDir()
			vm := Definition{
				Version: ZFSVolumeVersion, ID: NewID(), Name: "Live storage job", VCPUs: 1, MemoryMiB: 96, DiskGiB: 1,
				ZFSVolume: storage.VMVolumeRef{PoolGUID: "1", VolumeGUID: "51"},
			}
			if err := Save(definitions, vm); err != nil {
				t.Fatal(err)
			}
			input := StorageMoveSpec{VMID: vm.ID, Live: true, StorageMoveInput: StorageMoveInput{
				OperationID: NewID(), Revision: vm.Revision(), DestinationPoolGUID: "2",
				Requirements: storage.VMStorageRequirements{VMStorageConstraints: storage.VMStorageConstraints{Media: storage.VMStorageAny}},
			}}
			move := liveStorageMove{
				DestinationPool: input.DestinationPoolGUID,
				Receipt: StorageMoveReceipt{
					OperationID: input.OperationID, PreviousRevision: input.Revision, Source: vm.ZFSVolume,
					Destination: storage.VMVolumeRef{PoolGUID: "2", VolumeGUID: "52"}, CheckpointGUID: "53",
				},
				Mirror: systemDiskMirror{
					Job: input.OperationID, Source: mirrorDisk{Node: systemDiskNode, Set: zfsSystemDiskFDSet, Volume: "51"},
					Target: mirrorDisk{Node: "move-fixture", Set: mirrorSpareFDSet, Volume: "52"},
				},
			}
			if err := writePrivateJobRecord(jobDir, "request.json", input); err != nil {
				t.Fatal(err)
			}
			if err := writeLiveStorageMove(definitions, vm.ID, move); err != nil {
				t.Fatal(err)
			}
			beginCutover := func() error {
				move.Switching = true
				return beginLiveStorageCutover(ctx, jobDir, definitions, input, move)
			}
			cancel := func() error {
				return WithDefinitionLock(ctx, jobDir, true, func() error {
					request := input
					request.Cancel = true
					return requestLiveStorageCancellation(ctx, jobDir, definitions, request, input, storageMoveRecord{})
				})
			}
			if scenario.cancelFirst {
				if err := cancel(); err != nil {
					t.Fatal(err)
				}
				if err := beginCutover(); !errors.Is(err, errLiveStorageMoveCanceled) {
					t.Fatalf("cutover was allowed after accepting cancellation: %v", err)
				}
			} else {
				if err := beginCutover(); err != nil {
					t.Fatal(err)
				}
				if err := cancel(); !errors.Is(err, ErrLiveStorageMoveCommitted) {
					t.Fatalf("cancellation was allowed during cutover: %v", err)
				}
			}
			canceled, err := liveStorageCancelRequested(jobDir, input)
			if err != nil || canceled != scenario.cancelFirst {
				t.Fatalf("saved cancellation = %t, %v", canceled, err)
			}
			saved, err := readLiveStorageMove(definitions, vm.ID, input.StorageMoveInput)
			if err != nil || saved.Switching == scenario.cancelFirst {
				t.Fatalf("saved cutover = %t, %v", saved.Switching, err)
			}
			if err := EnsureVMStorageMoveIdle(definitions, vm.ID); !errors.Is(err, ErrVMStorageMoveInProgress) {
				t.Fatalf("an unfinished live move did not fence the definition: %v", err)
			}
		})
	}
}
