package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"virtualization-platform/compute-engine"
	"virtualization-platform/storage-engine"
)

func TestRetireVMWithOnlyDataDisks(t *testing.T) {
	dir := t.TempDir()
	vm := compute.Definition{Version: compute.Version, ID: compute.NewID(), Name: "Data disk VM",
		VCPUs: 1, MemoryMiB: 128, DiskGiB: 1, DataDiskController: true}
	vm.DataDisks[0] = compute.VMDataDisk{ID: compute.NewID(), Slot: 1, SizeGiB: 2}
	if err := compute.Save(dir, vm); err != nil {
		t.Fatal(err)
	}
	var checked int
	available := false
	ops := vmDeletionOperations{
		state:   func(context.Context, string) (string, error) { return "stopped", nil },
		inspect: func(string) (compute.ManagedVMState, error) { return compute.ManagedVMState{Directory: true}, nil },
		verifyDataDisks: func(retained compute.Definition) error {
			if retained.DataDisks != vm.DataDisks {
				t.Fatalf("retention verified a different disk: %+v", retained.DataDisks)
			}
			checked++
			if !available {
				return os.ErrNotExist
			}
			return nil
		},
	}
	input := VMDeleteInput{OperationID: compute.NewID(), VMDelete: VMDelete{Name: vm.Name, Revision: vm.Revision(), DiskPolicy: "keep"}}
	if _, err := deleteVM(t.Context(), dir, vm.ID, input, ops); err != (VMError{"vm_delete_storage"}) {
		t.Fatalf("retired a VM with a missing data disk: %v", err)
	}
	if _, err := compute.Load(dir, vm.ID); err != nil {
		t.Fatalf("failed preflight changed the VM: %v", err)
	}
	available = true
	result, err := deleteVM(t.Context(), dir, vm.ID, input, ops)
	if err != nil || result.Disk != "absent" || result.DataDiskCount != 1 || result.DiskPath != "" || checked != 3 {
		t.Fatalf("incorrect retention result: %+v with %d checks, %v", result, checked, err)
	}
}

func TestDeleteNativeVMBlocksDependentsAndKeepsReceipts(t *testing.T) {
	for _, policy := range []string{"delete", "keep"} {
		t.Run(policy, func(t *testing.T) {
			dir := t.TempDir()
			id := compute.NewID()
			ref := storage.VMVolumeRef{PoolGUID: "51", VolumeGUID: "52"}
			vm := compute.Definition{Version: compute.ZFSVolumeVersion, ID: id, Name: "ZFS deletion",
				VCPUs: 1, MemoryMiB: 128, DiskGiB: 1, ZFSVolume: ref}
			if err := compute.Save(dir, vm); err != nil {
				t.Fatal(err)
			}
			var deletes, cleanups int
			hasSnapshots, diskExists := true, true
			volume := storage.VMVolume{Ref: ref, Dataset: "testpool/bbhyper-vm-" + id, SizeBytes: 1 << 30}
			ops := vmDeletionOperations{
				state:   func(context.Context, string) (string, error) { return "stopped", nil },
				inspect: func(string) (compute.ManagedVMState, error) { return compute.ManagedVMState{}, nil },
				inspectVolume: func(_ context.Context, vmID string, actual storage.VMVolumeRef) (storage.VMVolume, error) {
					if !diskExists || vmID != id || actual != ref {
						return storage.VMVolume{}, storage.ErrVMVolumeChanged
					}
					return volume, nil
				},
				checkVolume: func(context.Context, compute.Definition) error {
					if hasSnapshots {
						return storage.ErrVMVolumeDependents
					}
					return nil
				},
				removeVolume: func(_ context.Context, vmID string, actual storage.VMVolumeRef) error {
					if vmID != id || actual != ref {
						t.Fatalf("attempted to delete another disk: %s %+v", vmID, actual)
					}
					deletes++
					diskExists = false
					if deletes == 1 {
						return storage.ErrZFSUnconfirmed
					}
					return nil
				},
				validateCleanup: func(context.Context, string) error { return nil },
				cleanup: func(context.Context, string) error {
					cleanups++
					return nil
				},
			}
			request := VMDeleteInput{OperationID: compute.NewID(), VMDelete: VMDelete{Name: vm.Name, Revision: vm.Revision(), DiskPolicy: policy}}
			if policy == "delete" {
				if _, err := deleteVM(t.Context(), dir, id, request, ops); err != (VMError{"vm_delete_zfs_dependents"}) {
					t.Fatalf("snapshot dependency was accepted: %v", err)
				}
				if archived, err := compute.DefinitionRetired(dir, id); archived || err != nil {
					t.Fatalf("preflight failure retired the VM: %v, %v", archived, err)
				}
				hasSnapshots = false
				if _, err := deleteVM(t.Context(), dir, id, request, ops); err != (VMError{"vm_delete_unknown"}) {
					t.Fatalf("interrupted native deletion returned %v", err)
				}
			}
			result, err := deleteVM(t.Context(), dir, id, request, ops)
			if err != nil {
				t.Fatal(err)
			}
			if policy == "keep" && (!diskExists || result.Disk != "retained" || result.DiskDataset != volume.Dataset || result.DiskVolume != ref || deletes != 0 || cleanups != 0) {
				t.Fatalf("retaining a volume changed storage or lost its identity: %+v", result)
			}
			if policy == "delete" && (diskExists || result.Disk != "removed" || result.DiskDataset != "" || result.DiskVolume.Valid() || deletes != 2 || cleanups != 1) {
				t.Fatalf("incorrect native deletion receipt: %+v", result)
			}
			if replay, err := deleteVM(t.Context(), dir, id, request, ops); err != nil || replay != result {
				t.Fatalf("native deletion did not replay the same receipt: %+v, %v", replay, err)
			}
		})
	}
}

func TestDeleteVMResumesWithTheOriginalDiskPolicy(t *testing.T) {
	dir, state := t.TempDir(), t.TempDir()
	library := filepath.Join(t.TempDir(), "library.iso")
	if err := os.WriteFile(library, []byte("permanent ISO"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, policy := range []string{"keep", "delete"} {
		t.Run(policy, func(t *testing.T) {
			var cleanCalls int
			running := true
			machine := compute.Definition{ID: compute.NewID(), Version: compute.Version, Name: "Delete fixture", VCPUs: 1, MemoryMiB: 128, DiskGiB: 1, ISO: "library.iso"}
			if policy == "keep" {
				machine.ISOSHA256 = strings.Repeat("a", 64)
				machine.ISOTemporary = true
				machine.ISOCacheID = compute.NewID()
			}
			if err := compute.Save(dir, machine); err != nil {
				t.Fatal(err)
			}
			vmState := filepath.Join(state, "bbhyper-guest-"+machine.ID)
			if err := os.Mkdir(vmState, 0700); err != nil {
				t.Fatal(err)
			}
			disk := filepath.Join(vmState, "disk.qcow2")
			if err := os.WriteFile(disk, []byte("known disposable guest disk"), 0600); err != nil {
				t.Fatal(err)
			}
			firstCleanup := errors.New("lost response after state cleanup")
			unsafe := false
			ops := vmDeletionOperations{
				state: func(context.Context, string) (string, error) {
					if running {
						return "running", nil
					}
					return "stopped", nil
				},
				inspect: func(id string) (compute.ManagedVMState, error) {
					return compute.InspectVMState(state, id)
				},
				validateCleanup: func(context.Context, string) error {
					if unsafe {
						return compute.ErrVMStateLayout
					}
					return nil
				},
				cleanup: func(_ context.Context, id string) error {
					if id != machine.ID {
						t.Fatalf("cleanup hit a different VM: %s", id)
					}
					cleanCalls++
					if cleanCalls == 1 {
						if err := os.Remove(disk); err != nil {
							return err
						}
						if err := os.Remove(vmState); err != nil {
							return err
						}
						return firstCleanup
					}
					return nil
				},
			}
			input := VMDeleteInput{OperationID: compute.NewID(), VMDelete: VMDelete{
				Revision: machine.Revision(), Name: machine.Name, DiskPolicy: policy,
			}}
			del := func(request VMDeleteInput) (VMDeleteResult, error) {
				t.Helper()
				return deleteVM(t.Context(), dir, machine.ID, request, ops)
			}
			check := func(request VMDeleteInput, code string) {
				t.Helper()
				_, err := del(request)
				var rejected VMError
				if !errors.As(err, &rejected) || rejected.Code != code {
					t.Fatalf("want %s, got %v", code, err)
				}
			}
			check(input, "vm_delete_active")
			running = false
			wrongName := input
			wrongName.Name = "another vm"
			check(wrongName, "vm_revision_changed")
			if policy == "delete" {
				unsafe = true
				check(input, "vm_delete_storage")
				unsafe = false
			}
			if archived, err := compute.DefinitionRetired(dir, machine.ID); err != nil || archived {
				t.Fatalf("rejected deletion retired the VM: %v %v", archived, err)
			}
			if policy == "delete" {
				_, err := del(input)
				if !errors.Is(err, firstCleanup) {
					t.Fatalf("interrupted cleanup: %v", err)
				}
				changed := input
				changed.DiskPolicy = "keep"
				check(changed, "vm_delete_conflict")
			}
			result, err := del(input)
			if err != nil || result.ID != machine.ID {
				t.Fatalf("deletion: %+v %v", result, err)
			}
			if _, err := compute.Load(dir, machine.ID); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("live definition remained: %v", err)
			}
			if err := compute.Save(dir, machine); !errors.Is(err, compute.ErrVMRetired) {
				t.Fatalf("retired identifier could be reused: %v", err)
			}
			if policy == "keep" {
				data, err := os.ReadFile(disk)
				if err != nil || string(data) != "known disposable guest disk" || cleanCalls != 0 || result.Disk != "retained" ||
					result.DiskPath != compute.SystemDiskPath(machine.ID) || result.TemporaryISO == nil ||
					result.TemporaryISO.ID != machine.ISOCacheID {
					t.Fatalf("disk retention or temporary ISO metadata mismatch: %+v %v", result, err)
				}
			} else if _, err := os.Lstat(disk); !errors.Is(err, os.ErrNotExist) || result.Disk != "removed" ||
				result.DiskPath != "" || result.TemporaryISO != nil || cleanCalls != 2 {
				t.Fatalf("disk removal or permanence mismatch: %+v %v", result, err)
			}
			replay, err := del(input)
			if err != nil || replay.ID != result.ID || replay.Disk != result.Disk || replay.DiskPath != result.DiskPath {
				t.Fatalf("completed deletion was not replayed: %+v %v", replay, err)
			}
			if policy == "delete" && cleanCalls != 2 {
				t.Fatal("completed deletion touched storage again")
			}
		})
	}
	if data, err := os.ReadFile(library); err != nil || string(data) != "permanent ISO" {
		t.Fatalf("unrelated ISO changed: %v", err)
	}
}
