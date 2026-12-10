package compute

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestMountedSystemDiskUsesVerifiedQCOW2Descriptor(t *testing.T) {
	vm := Definition{Version: Version, ID: NewID(), Name: "mounted", VCPUs: 1, MemoryMiB: 512, DiskGiB: 1, SystemDiskStorageID: NewID()}
	args, err := qemuArguments(vm, "/var/lib/local/disk.qcow2", "/run/guest/qmp.sock", "", "kvm")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(args, "fd=3,set=3,opaque="+vm.systemDiskIdentity()) {
		t.Fatalf("QEMU is missing the selected disk descriptor: %v", args)
	}
	block, err := fileBlock(systemDiskNode, "qcow2", zfsSystemDiskPath, false, true)
	if err != nil || !slices.Contains(args, block) {
		t.Fatalf("QEMU did not open the QCOW2 on the selected datastore: %v", args)
	}
}

func TestMountedSystemDiskRefusesDifferentDatastoreIdentity(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the managed disk must be owned by root")
	}
	if _, err := exec.LookPath(imageTool); err != nil {
		t.Skip("qemu-img is required")
	}
	vm := Definition{Version: Version, ID: NewID(), Name: "mounted", VCPUs: 1, MemoryMiB: 512, DiskGiB: 1, SystemDiskStorageID: NewID()}
	name := mountedSystemDiskName(vm.ID)
	dir := t.TempDir()
	path := filepath.Join(dir, name)
	if err := provisionDiskWithSetup(context.Background(), path, vm.DiskGiB, func(file *os.File) error {
		return unix.Fsetxattr(int(file.Fd()), systemDiskIdentityAttribute, []byte(vm.systemDiskIdentity()), unix.XATTR_CREATE)
	}); err != nil {
		t.Fatal(err)
	}
	store, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	disk, err := openSystemDiskInStore(store, vm, os.O_RDONLY)
	if err != nil {
		t.Fatal(err)
	}
	disk.Close()
	vm.SystemDiskStorageID = NewID()
	if wrong, err := openSystemDiskInStore(store, vm, os.O_RDONLY); !errors.Is(err, ErrMountedSystemDisk) {
		if wrong != nil {
			wrong.Close()
		}
		t.Fatalf("a file from another datastore must be refused, got %v", err)
	}
}

func TestMountedImportedDiskVerifiesTheImportReceipt(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the managed disk must be owned by root")
	}
	if _, err := exec.LookPath(imageTool); err != nil {
		t.Skip("qemu-img is required")
	}
	vm := Definition{Version: Version, ID: NewID(), Name: "imported", VCPUs: 1, MemoryMiB: 512, SystemDiskStorageID: NewID()}
	const size = uint64(1 << 30)
	vm = withImportedDisk(vm, strings.Repeat("a", 64), DiskConversion{Format: "qcow2", SourceFormat: "vhdx", VirtualBytes: size})
	if err := vm.Validate(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), mountedSystemDiskName(vm.ID))
	if err := provisionDiskWithSetup(ctx, path, vm.DiskGiB, func(file *os.File) error {
		return stampMountedSystemDisk(file, vm)
	}); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := verifyMountedSystemDiskFile(file, vm); err != nil {
		t.Fatal(err)
	}
	vm.ImportedDisk.Request = strings.Repeat("b", 64)
	if err := verifyMountedSystemDiskFile(file, vm); !errors.Is(err, ErrMountedSystemDisk) {
		t.Fatalf("disk accepted with a different import receipt: %v", err)
	}
	vm.ImportedDisk = ImportedDisk{}
	if err := verifyMountedSystemDiskFile(file, vm); !errors.Is(err, ErrMountedSystemDisk) {
		t.Fatalf("disk accepted without its expected import receipt: %v", err)
	}
}
