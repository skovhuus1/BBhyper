package backup

import (
	"bytes"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalBackupLocationValidation(t *testing.T) {
	request := LocalRepositoryRequest{RepositoryID: "579e64c6-40b1-443c-82e7-942df1530103", StorageID: "370c019a-e471-4cc7-946d-694a0bf8f8dd",
		Directory: "Guest backups/Datacenter", MaximumBytes: 1 << 30}
	if !request.Valid() {
		t.Fatal("an approved relative location was refused")
	}
	for _, value := range []string{"/var/lib", "../backups", "backups/../../var", "backups//folder", ".", ".hidden/folder", "backups\\folder", " backup"} {
		invalid := request
		invalid.Directory = value
		if invalid.Valid() {
			t.Errorf("invalid backup location accepted: %q", value)
		}
	}
}

func TestNativeLocalRepositoryCapacity(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root-owned local backup repositories")
	}
	ctx := t.Context()
	root, registry := t.TempDir(), t.TempDir()
	if err := os.Chmod(registry, 0700); err != nil {
		t.Fatal(err)
	}
	storage, err := readLocalBackupStorage(root, "Local fixture", false)
	if errors.Is(err, ErrLocalBackupStorage) {
		t.Skip("requires a writable native local filesystem")
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Run("restore storage directory", func(t *testing.T) {
		reserved := filepath.Join(root, DiskRestoreDirectory)
		if err := os.Symlink(t.TempDir(), reserved); err != nil {
			t.Fatal(err)
		}
		if _, err := openDiskRestoreStorage(storage, true); !errors.Is(err, ErrLocalBackupStorage) {
			t.Fatalf("restore accepted a symlink: %v", err)
		}
		if err := os.Remove(reserved); err != nil {
			t.Fatal(err)
		}
		incorrectMount := storage
		incorrectMount.mountID = "changed"
		if _, err := openDiskRestoreStorage(incorrectMount, true); !errors.Is(err, ErrLocalBackupStorage) {
			t.Fatalf("restore accepted replaced storage: %v", err)
		}
		selected, err := openDiskRestoreStorage(storage, true)
		if err != nil || selected.Path != reserved || selected.Name != storage.Name {
			t.Fatalf("restore did not open the selected storage: %+v, %v", selected, err)
		}
		defer selected.Dir.Close()
		if err := os.Chmod(reserved, 0755); err != nil {
			t.Fatal(err)
		}
		if _, err := openDiskRestoreStorage(storage, false); !errors.Is(err, ErrLocalBackupStorage) {
			t.Fatalf("restore accepted a nonprivate directory: %v", err)
		}
	})
	repositoryID := "579e64c6-40b1-443c-82e7-942df1530103"
	request := LocalRepositoryRegistration{LocalRepositoryRequest: LocalRepositoryRequest{
		RepositoryID: repositoryID, StorageID: storage.ID, Directory: "Guest backups/Datacenter", MaximumBytes: DiskChunkBytes + (128 << 10),
	}, Name: "Local backup fixture"}

	symlink := filepath.Join(root, "outside")
	if err := os.Symlink(t.TempDir(), symlink); err != nil {
		t.Fatal(err)
	}
	unsafe := request
	unsafe.Directory = "outside/created"
	if _, err := registerLocalRepository(ctx, storage, unsafe, registry); err == nil {
		t.Fatal("a symlink escaped the approved backup storage")
	}
	target := filepath.Join(root, request.Directory)
	preflight, err := testLocalRepository(storage, request.LocalRepositoryRequest)
	if err != nil || !preflight.Ready || !preflight.ProbeCleaned || preflight.AvailableBytes != request.MaximumBytes {
		t.Fatalf("local storage test returned %+v, %v", preflight, err)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("preflight created the repository directory: %v", err)
	}
	for range 2 {
		result, err := registerLocalRepository(ctx, storage, request, registry)
		if err != nil || !result.Ready {
			t.Fatalf("local registration returned %+v, %v", result, err)
		}
	}
	registryRoot, err := os.OpenRoot(registry)
	if err != nil {
		t.Fatal(err)
	}
	defer registryRoot.Close()
	description, err := readManagedRepository(registryRoot, repositoryID)
	if err != nil || description.StorageFingerprint != storage.fingerprint {
		t.Fatalf("unexpected local registration: %+v, %v", description, err)
	}
	otherFilesystem := description
	otherFilesystem.StorageFingerprint = strings.Repeat("d", 64)
	if _, err := otherFilesystem.open(); !errors.Is(err, ErrLocalBackupStorage) {
		t.Fatalf("repository accepted a different underlying filesystem: %v", err)
	}

	local, err := OpenRepository(target)
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	small := make([]byte, 256<<10)
	point := publishChunkTestPoint(t, local, chunkTestFull, bytes.NewReader(small), uint64(len(small)), nil, nil)
	before, err := storedBackupBytes(ctx, local.root)
	if err != nil || before == 0 {
		t.Fatalf("cannot measure the committed point: %d, %v", before, err)
	}
	disk := make([]byte, 2*DiskChunkBytes)
	rand.Read(disk)
	failed, err := local.BeginWithContext(ctx, chunkTestFailed)
	if err != nil {
		t.Fatal(err)
	}
	_, err = failed.WriteChunkedDisk(ctx, chunkTestVM, uint64(len(disk)), bytes.NewReader(disk), nil, nil)
	failed.Close()
	if !errors.Is(err, ErrRepositoryCapacity) {
		t.Fatalf("backup exceeding local capacity returned %v", err)
	}
	after, err := storedBackupBytes(ctx, local.root)
	if err != nil || after != before {
		t.Fatalf("capacity rejection left data behind: before %d, after %d, error %v", before, after, err)
	}
	read, err := local.OpenPoint(point.Manifest.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	if err := read.Verify(ctx); err != nil {
		t.Fatalf("the committed backup changed after a rejection: %v", err)
	}
	view, err := readManagedCatalog(ctx, registry, CatalogQuery{})
	if err != nil || len(view.Repositories) != 1 || view.Repositories[0].CapacityBytes != request.MaximumBytes ||
		view.Repositories[0].FreeBytes != request.MaximumBytes-before {
		t.Fatalf("catalog capacity does not reflect the configured budget: %+v, %v", view, err)
	}
}
