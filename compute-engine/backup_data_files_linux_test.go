package compute

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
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
	if compute := os.Getenv("BBHYPER_TEST_BACKUP_COMPUTE"); compute != "" && os.Getenv("BBHYPER_TEST_BACKUP_MOUNT") == "1" {
		t.Run("mount selected data disk read-only", func(t *testing.T) {
			devices, err := ListBackupDiskFilesystems(t.Context(), sealed, second.ID)
			if err != nil || len(devices) != 1 || devices[0].Type != "ext4" {
				t.Fatalf("discover selected data disk: %+v, %v", devices, err)
			}
			checkNativeBackupMount(t, compute, repositoryPath, sealed, second.ID, devices[0].Device, "proof.bin", records[2].content, "")
			t.Log("BBHYPER_SELECTED_DATA_DISK_MOUNTED_READ_ONLY")
		})
	}
	t.Run("restore whole data disk", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "data-disk.qcow2")
		cancelled, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := RestoreBackupDisk(cancelled, sealed, second.ID, target); !errors.Is(err, context.Canceled) {
			t.Fatalf("restore of a cancelled data disk: %v", err)
		}
		if _, err := RestoreBackupDisk(t.Context(), sealed, missing.BackupDiskID, target); !errors.Is(err, backup.ErrDataDiskMissing) {
			t.Fatalf("restore accepted an unknown disk: %v", err)
		}
		if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("an incomplete restore was published: %v", err)
		}
		restored, err := RestoreBackupDisk(t.Context(), sealed, second.ID, target)
		if err != nil || restored.Format != "qcow2" || restored.VirtualBytes != second.SizeGiB<<30 {
			t.Fatalf("restore the selected data disk: %+v, %v", restored, err)
		}
		if _, err := RestoreBackupDisk(t.Context(), sealed, first.ID, target); !errors.Is(err, os.ErrExist) {
			t.Fatalf("restore replaced an occupied destination: %v", err)
		}
		checkRestoredDataDisk(t, filepath.Join(work, second.fileName()+".raw"), target)
	})
	if compute := os.Getenv("BBHYPER_TEST_BACKUP_COMPUTE"); compute != "" {
		t.Run("restore whole data disk via CLI", func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "cli-data-disk.qcow2")
			args := []string{"backup", "restore-disk", "--repository-id", registration.ID, "--id", id, "--target", target}
			for _, invalid := range [][]string{
				{"--disk-id", first.ID},
				{"--disk-id", first.ID, "--expect-manifest", strings.Repeat("0", 64)},
				{"--disk-id", missing.BackupDiskID, "--expect-manifest", point.SHA256},
				{"--disk-id", first.ID, "--expect-manifest", point.SHA256, "--repository", repositoryPath},
			} {
				output, err := exec.CommandContext(t.Context(), compute, slices.Concat(args, invalid)...).CombinedOutput()
				if err == nil {
					t.Fatalf("an invalid source produced a successful receipt: %s", output)
				}
				if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("restore published a disk from an invalid source: %v", err)
				}
			}
			args = append(args, "--disk-id", first.ID, "--expect-manifest", point.SHA256)
			output, err := exec.CommandContext(t.Context(), compute, args...).CombinedOutput()
			var receipt struct {
				RecoveryPointID string `json:"recoveryPointId"`
				ManifestSHA256  string `json:"manifestSha256"`
				DiskID          string `json:"diskId"`
				Target          string `json:"target"`
				DiskConversion
			}
			if err != nil || json.Unmarshal(output, &receipt) != nil || receipt.DiskID != first.ID ||
				receipt.RecoveryPointID != id || receipt.ManifestSHA256 != point.SHA256 || receipt.Target != target ||
				receipt.Format != "qcow2" || receipt.VirtualBytes != first.SizeGiB<<30 {
				t.Fatalf("restore-disk CLI receipt: %v: %s", err, output)
			}
			checkRestoredDataDisk(t, filepath.Join(work, first.fileName()+".raw"), target)
		})
	}
	t.Run("restore into managed import", func(t *testing.T) {
		inbox := t.TempDir()
		if err := os.Chmod(inbox, 0700); err != nil {
			t.Fatal(err)
		}
		jobID := NewID()
		input := backup.DiskRestoreRequest{VerificationRequest: source, DiskID: second.ID}
		target := filepath.Join(inbox, backup.RestoredDiskName(jobID))
		result, err := restoreDiskToInbox(t.Context(), jobID, input, inbox)
		status := backup.DiskRestoreStatus{State: "completed", Receipt: &result}
		if err != nil || !status.Valid(jobID, input) || result.VirtualBytes != second.SizeGiB<<30 {
			t.Fatalf("restore into managed import: %+v, %v", result, err)
		}
		checkRestoredDataDisk(t, filepath.Join(work, second.fileName()+".raw"), target)
		original, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		replayed, err := restoreDiskToInbox(t.Context(), jobID, input, inbox)
		if err != nil || replayed.VirtualBytes != result.VirtualBytes || replayed.DiskName != result.DiskName {
			t.Fatalf("receipt recovery did not reuse the completed disk: %+v, %v", replayed, err)
		}
		if after, err := os.Stat(target); err != nil || !os.SameFile(original, after) {
			t.Fatalf("the replay replaced the disk: %v", err)
		}
		input.DiskID = first.ID
		if _, err := restoreDiskToInbox(t.Context(), jobID, input, inbox); !errors.Is(err, ErrBackupJobConflict) {
			t.Fatalf("a reused job with a different disk was accepted: %v", err)
		}
		conflict := NewID()
		if err := os.Symlink(target, filepath.Join(inbox, backup.RestoredDiskName(conflict))); err != nil {
			t.Fatal(err)
		}
		if _, err := restoreDiskToInbox(t.Context(), conflict, input, inbox); !errors.Is(err, ErrBackupJobConflict) {
			t.Fatalf("the destination symlink was accepted: %v", err)
		}
		input.ManifestSHA256 = strings.Repeat("0", 64)
		rejected := NewID()
		if _, err := restoreDiskToInbox(t.Context(), rejected, input, inbox); !errors.Is(err, backup.ErrIntegrity) {
			t.Fatalf("wrong manifest was accepted: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(inbox, backup.RestoredDiskName(rejected))); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a failed restore left a public disk: %v", err)
		}
	})
	if err := sealed.Verify(ctx); err != nil {
		t.Fatalf("recovering guest files or disks altered the backup: %v", err)
	}
	mismatched := point.Manifest
	mismatched.Definition = []byte("{}")
	if _, _, err := mismatched.DiskFile(first.ID); !errors.Is(err, backup.ErrIntegrity) {
		t.Fatalf("the backup file must match its recorded disk metadata: %v", err)
	}
}

func checkRestoredDataDisk(t *testing.T, raw, target string) {
	t.Helper()
	if info, err := os.Stat(target); err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		t.Fatalf("restored disk is not a private regular file: %v, %v", info, err)
	}
	if output, err := exec.CommandContext(t.Context(), imageTool, "compare", "-f", "raw", "-F", "qcow2", raw, target).CombinedOutput(); err != nil {
		t.Fatalf("restored disk differs from the original: %v: %s", err, output)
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
