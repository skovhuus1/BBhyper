package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"virtualization-platform/compute-engine"
)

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
