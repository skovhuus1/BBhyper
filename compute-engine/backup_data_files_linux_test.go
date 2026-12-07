package compute

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"virtualization-platform/backup-engine"
)

func TestNativeBackupDataDiskFileRecovery(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_BACKUP_FILES") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable Debian system with guestfish and Bubblewrap")
	}
	ctx := t.Context()
	work := t.TempDir()
	repositoryPath := filepath.Join(work, "repository")
	downloads := filepath.Join(work, "downloads")
	for _, directory := range []string{repositoryPath, downloads} {
		if err := os.Mkdir(directory, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := backup.Initialize(repositoryPath); err != nil {
		t.Fatal(err)
	}
	registration := backup.ManagedRepository{ID: NewID(), Name: "Data disk recovery fixture", Path: repositoryPath}
	if err := backup.RegisterManagedRepository(registration); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(filepath.Join(backup.ManagedRepositoriesDir, registration.ID+".json")) })
	repo, err := backup.OpenRegisteredRepository(registration.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	vm := Definition{Version: Version, ID: NewID(), Name: "Multi-disk backup", VCPUs: 1, MemoryMiB: 384}
	first := VMDataDisk{ID: NewID(), Slot: 2, SizeGiB: 1}
	second := VMDataDisk{ID: NewID(), Slot: 5, SizeGiB: 2}
	vm.DataDisks[1], vm.DataDisks[4] = first, second
	records := []struct {
		id       string
		artifact string
		size     int64
		content  []byte
	}{
		{"", backup.DiskName, 48 << 20, []byte{0, 0xff, 's'}},
		{first.ID, first.fileName(), 1 << 30, []byte{0, 0xff, 'a'}},
		{second.ID, second.fileName(), 2 << 30, []byte{0, 0xff, 'b'}},
	}
	id := NewID()
	point := func() backup.RecoveryPoint {
		stage, err := repo.Begin(id)
		if err != nil {
			t.Fatal(err)
		}
		defer stage.Close()
		files := make([]backup.File, 0, len(records))
		for _, record := range records {
			files = append(files, writeBackupDataDiskFixture(t, work, stage, record.artifact, record.size, record.content))
		}
		vm.ImportedDisk = ImportedDisk{SourceFormat: "raw", VirtualBytes: uint64(records[0].size), Request: files[0].SHA256}
		vm.DiskGiB = vm.ImportedDisk.sizeGiB()
		definition, err := json.Marshal(vm)
		if err != nil {
			t.Fatal(err)
		}
		sealed, err := stage.Seal(backup.Manifest{
			ID: id, Version: backup.Version, VMID: vm.ID, CreatedAt: time.Now().UTC(),
			Definition: definition, VirtualBytes: uint64(records[0].size), Files: files,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := stage.Publish(); err != nil {
			t.Fatal(err)
		}
		return sealed
	}()
	catalogQuery := backup.CatalogQuery{RepositoryID: registration.ID, Limit: 25}
	catalog, err := backup.ReadManagedCatalog(ctx, catalogQuery)
	disks := []backup.PointDataDisk{{ID: first.ID, Slot: first.Slot, SizeGiB: first.SizeGiB}, {ID: second.ID, Slot: second.Slot, SizeGiB: second.SizeGiB}}
	if err != nil || !catalog.Valid(catalogQuery) || len(catalog.Points) != 1 || !reflect.DeepEqual(catalog.Points[0].DataDisks, disks) {
		t.Fatalf("the catalog did not expose the backed-up data disks: %+v, %v", catalog, err)
	}
	source := backup.VerificationRequest{RepositoryID: registration.ID, PointID: id, ManifestSHA256: point.SHA256}
	tests := []string{"system", "data disk 2", "data disk 5"}
	for index, record := range records {
		t.Run(tests[index], func(t *testing.T) {
			query := RecoveryDiskFileQuery{Backup: &source, BackupDiskID: record.id, Action: "filesystems"}
			page, err := BrowseRecoveryDisk(t.Context(), query)
			if err != nil || !page.ValidFor(query) || len(page.Filesystems) != 1 || page.Filesystems[0].Type != "ext4" {
				t.Fatalf("read the selected disk's filesystem: %+v, %v", page, err)
			}
			query.Action, query.Device = "entry", page.Filesystems[0].Device
			query.PathBase64 = base64.StdEncoding.EncodeToString([]byte("/proof.bin"))
			download, err := prepareRecoveryDownload(t.Context(), downloads, RecoveryDownloadRequest{ID: NewID(), Query: query})
			if err != nil {
				t.Fatal(err)
			}
			file, _, err := openRecoveryDownload(downloads, download.ID)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			content, err := io.ReadAll(file)
			if err != nil || !bytes.Equal(content, record.content) {
				t.Fatalf("selected disk contents differ: %x, %v", content, err)
			}
		})
	}
	missing := RecoveryDiskFileQuery{Backup: &source, BackupDiskID: NewID(), Action: "filesystems"}
	if _, err := BrowseRecoveryDisk(ctx, missing); !errors.Is(err, backup.ErrDataDiskMissing) {
		t.Fatalf("a missing data disk did not fail before browsing: %v", err)
	}
	missing.Action, missing.Device, missing.PathBase64 = "entry", "/dev/sda", "L3Byb29mLmJpbg=="
	request := RecoveryDownloadRequest{ID: NewID(), Query: missing}
	if _, err := prepareRecoveryDownload(ctx, downloads, request); !errors.Is(err, backup.ErrDataDiskMissing) {
		t.Fatalf("a missing data disk did not fail before extraction: %v", err)
	}
	if _, _, err := openRecoveryDownload(downloads, request.ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a rejected data disk left a published download: %v", err)
	}
	sealed, err := repo.OpenPoint(id)
	if err != nil {
		t.Fatal(err)
	}
	defer sealed.Close()
	if err := sealed.Verify(ctx); err != nil {
		t.Fatalf("reading guest files altered the backup: %v", err)
	}
	mismatched := point.Manifest
	mismatched.Definition = []byte("{}")
	if _, _, err := mismatched.DiskFile(first.ID); !errors.Is(err, backup.ErrIntegrity) {
		t.Fatalf("the backup file must match its recorded disk metadata: %v", err)
	}
}

func writeBackupDataDiskFixture(t *testing.T, work string, stage *backup.Stage, artifact string, size int64, content []byte) backup.File {
	t.Helper()
	tree := filepath.Join(work, artifact+".tree")
	if err := os.Mkdir(tree, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "proof.bin"), content, 0600); err != nil {
		t.Fatal(err)
	}
	raw := filepath.Join(work, artifact+".raw")
	file, err := os.OpenFile(raw, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	err = file.Truncate(size)
	file.Close()
	if err != nil {
		t.Fatal(err)
	}
	if output, err := exec.CommandContext(t.Context(), "/usr/sbin/mkfs.ext4", "-F", "-q", "-d", tree, raw).CombinedOutput(); err != nil {
		t.Fatalf("format %s: %v: %s", artifact, err, output)
	}
	if _, err := ConvertDisk(t.Context(), raw, "raw", filepath.Join(filepath.Dir(stage.DiskPath()), artifact)); err != nil {
		t.Fatal(err)
	}
	entry, err := stage.Fingerprint(t.Context(), artifact)
	if err != nil {
		t.Fatal(err)
	}
	return entry
}
