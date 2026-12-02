package backup

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeManagedBackupCatalog(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_MANAGED_BACKUP") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable Linux filesystem")
	}
	work := t.TempDir()
	path := filepath.Join(work, "private-mount")
	registry := filepath.Join(work, "private-registry")
	descriptor := ManagedRepository{ID: "2d8e6751-2403-405a-9b72-54b3a5abf7b0", Name: "Lokal backup", Path: path}
	for _, location := range []string{path, path + "-replacement"} {
		if err := os.Mkdir(location, 0700); err != nil {
			t.Fatal(err)
		}
		if err := Initialize(location); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := registerManagedRepository(registry, descriptor); err != nil {
			t.Fatal(err)
		}
	}
	mismatch := descriptor
	mismatch.ID = "cab7081a-e3b2-42f5-914a-c02653a79df1"
	if err := registerManagedRepository(registry, mismatch); !errors.Is(err, ErrManagedRepository) {
		t.Fatalf("the same disk received another repository ID: %v", err)
	}

	pointID, vmID := "0d407872-6b0b-462e-826f-52dc6ad37bc9", "8ff108ce-dbfb-4b3b-b97f-1cccf5dd089f"
	badPointID := "b35d05f8-381c-4c64-bcba-42bbe05384d6"
	start := time.Now().UTC()
	repository, err := OpenRepository(path)
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	stage, err := repository.Begin(pointID)
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()
	if err := stage.Root().WriteFile(DiskName, []byte{1, 2, 3}, 0600); err != nil {
		t.Fatal(err)
	}
	data, err := stage.Fingerprint(t.Context(), DiskName)
	if err != nil {
		t.Fatal(err)
	}
	point, err := stage.Seal(Manifest{
		Version: Version, ID: pointID, VMID: vmID, CreatedAt: start, VirtualBytes: 512,
		Definition: []byte(`{"name":"Guest one","private":"hidden-definition"}`), Files: []File{data},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := stage.Publish(); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(path, badPointID), 0700); err != nil {
		t.Fatal(err)
	}
	report := RestoreReport{
		ID: "fe6f3692-9823-4066-bdf2-10346a314b0c", RecoveryPointID: pointID, ManifestSHA256: point.SHA256,
		TestVMID: "3eb69073-c45c-4624-9505-c8df74c20bf7", StartedAt: start, FinishedAt: start.Add(time.Minute),
		BackupCompleted: true, IntegrityVerified: true, BootVerified: true, GuestAgentVerified: true,
		RestoreTested: true, ApplicationHealthStatus: "failed", CleanupCompleted: true, Error: "private-case-error",
	}
	if err := repository.SaveRestoreReport(report); err != nil {
		t.Fatal(err)
	}

	read := func(query CatalogQuery) Catalog {
		t.Helper()
		result, err := readManagedCatalog(t.Context(), registry, query)
		if err != nil || !result.Valid(query) {
			t.Fatalf("read catalog: %+v, %v", result, err)
		}
		raw, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		for _, private := range []string{"private-mount", "hidden-definition", "private-case-error", report.TestVMID} {
			if strings.Contains(string(raw), private) {
				t.Fatalf("public catalog leaked %q", private)
			}
		}
		return result
	}
	list := read(CatalogQuery{})
	if len(list.Repositories) != 1 || !list.Repositories[0].Available || list.Repositories[0].CapacityBytes == 0 {
		t.Fatalf("available repository missing: %+v", list)
	}
	query := CatalogQuery{RepositoryID: descriptor.ID, Limit: 1}
	first := read(query)
	if len(first.Points) != 1 || first.Points[0].VMName != "Guest one" || first.Points[0].ManifestSHA256 != point.SHA256 ||
		first.NextOffset == nil || *first.NextOffset != 1 {
		t.Fatalf("healthy recovery point or pagination missing: %+v", first)
	}
	query.Offset = *first.NextOffset
	if second := read(query); len(second.Points) != 1 || second.Points[0].ID != badPointID || second.Points[0].Readable {
		t.Fatalf("corrupted recovery point was not isolated: %+v", second)
	}
	if reports := read(CatalogQuery{RepositoryID: descriptor.ID, PointID: pointID, Limit: 1}); len(reports.Reports) != 1 ||
		!reports.Reports[0].RestoreTested || !reports.Reports[0].Failed {
		t.Fatalf("unexpected recovery report: %+v", reports)
	}
	if err := os.Rename(path, path+"-disconnected"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+"-replacement", path); err != nil {
		t.Fatal(err)
	}
	list = read(CatalogQuery{})
	if len(list.Repositories) != 1 || list.Repositories[0].Available {
		t.Fatalf("a different repository at the same path was accepted: %+v", list)
	}
	if _, err := readManagedCatalog(t.Context(), registry, query); !errors.Is(err, ErrManagedRepository) {
		t.Fatalf("different repository was browsable: %v", err)
	}
}
