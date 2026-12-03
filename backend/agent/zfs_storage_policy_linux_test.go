//go:build linux

package agent

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"virtualization-platform/compute-engine"
	"virtualization-platform/storage-engine"
)

func TestNativeZFSVMStorageEdit(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_ZFS_VM") != "1" || os.Geteuid() != 0 {
		t.Skip("requires OpenZFS and BBHyper VM units on a disposable Linux node")
	}
	ctx := t.Context()
	id := compute.NewID()
	folder := t.TempDir()
	disks := []string{filepath.Join(folder, "left.img"), filepath.Join(folder, "right.img")}
	for _, path := range disks {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(path, 2<<30); err != nil {
			t.Fatal(err)
		}
	}
	pool := "bbh-policy-test-" + id[:8]
	if output, err := exec.CommandContext(ctx, "zpool", "create", "-o", "cachefile=none", "-m", "none", pool,
		"mirror", disks[0], disks[1]).CombinedOutput(); err != nil {
		t.Fatalf("create disposable mirror: %s: %v", output, err)
	}
	t.Cleanup(func() {
		if output, err := exec.Command("zpool", "destroy", pool).CombinedOutput(); err != nil {
			t.Errorf("remove disposable mirror: %s: %v", output, err)
		}
	})
	output, err := exec.CommandContext(ctx, "zpool", "get", "-Hp", "-o", "value", "guid", pool).Output()
	if err != nil {
		t.Fatal(err)
	}
	const diskBytes = 1 << 30
	volume, err := storage.CreateVMVolume(ctx, id, strings.TrimSpace(string(output)), diskBytes)
	if err != nil {
		t.Fatal(err)
	}
	vm := compute.Definition{Version: compute.ZFSVolumeVersion, ID: id, Name: "Existing OpenZFS system disk",
		VCPUs: 1, MemoryMiB: 256, DiskGiB: 1, ZFSVolume: volume.Ref}
	if err := compute.Save(compute.DefinitionsDir, vm); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Remove(filepath.Join(compute.DefinitionsDir, id+".json")); err != nil {
			t.Errorf("remove disposable VM definition: %v", err)
		}
	})
	device, err := storage.OpenVMVolumeDevice(ctx, id, volume.Ref, volume.SizeBytes)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("existing VM disk")
	_, writeErr := device.WriteAt(payload, 4096)
	if err := errors.Join(writeErr, device.Close()); err != nil {
		t.Fatal(err)
	}
	first := compute.StoragePolicyAssignment{ID: compute.NewID(), Revision: 1, Name: "Mirror",
		Constraints: storage.VMStorageConstraints{Media: storage.VMStorageAny, VdevFailures: 1}}
	edit := func(operation, revision string, policy compute.StoragePolicyAssignment, want string) VMEditResult {
		t.Helper()
		result, err := (Linux{}).EditVM(ctx, id, VMEditInput{OperationID: operation, VMEdit: VMEdit{
			Revision: revision, Name: vm.Name, VCPUs: vm.VCPUs, MemoryMiB: vm.MemoryMiB,
			StoragePolicy: &VMStoragePolicyEdit{ID: policy.ID, Revision: policy.Revision,
				Placement: &VMStoragePlacement{Policy: policy, PoolGUID: volume.Ref.PoolGUID}},
		}})
		if want == "" && err != nil || want != "" && err != (VMError{want}) {
			t.Fatalf("apply %s: got %v, want %q", policy.Name, err, want)
		}
		return result
	}
	operation := compute.NewID()
	saved := edit(operation, vm.Revision(), first, "")
	if replay := edit(operation, vm.Revision(), first, ""); replay != saved {
		t.Fatalf("replayed edit returned a different revision: %+v", replay)
	}
	stronger := first
	stronger.ID, stronger.Name, stronger.Constraints.VdevFailures = compute.NewID(), "Two failures", 2
	edit(compute.NewID(), saved.Revision, stronger, storage.VMStoragePolicyMismatch)
	second := first
	second.ID, second.Name, second.Constraints.VdevFailures = compute.NewID(), "Any layout", 0
	updated := edit(compute.NewID(), saved.Revision, second, "")
	actual, err := compute.Load(compute.DefinitionsDir, id)
	if err != nil || actual.Revision() != updated.Revision || actual.ZFSVolume != volume.Ref || actual.StoragePolicy != second {
		t.Fatalf("saved policy or original disk changed unexpectedly: %+v, %v", actual, err)
	}
	file, err := storage.OpenVMVolumeForRead(ctx, id, volume.Ref, volume.SizeBytes)
	if err != nil {
		t.Fatal(err)
	}
	stored := make([]byte, len(payload))
	_, readErr := file.ReadAt(stored, 4096)
	if err := errors.Join(readErr, file.Close()); err != nil || !bytes.Equal(stored, payload) {
		t.Fatalf("disk contents changed when applying policies: %q, %v", stored, err)
	}
}
