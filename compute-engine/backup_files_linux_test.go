package compute

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"virtualization-platform/backup-engine"
)

func TestGuestRecoveryCommandStartsBeforeReadingOperations(t *testing.T) {
	t.Run("keeps operation output intact", func(t *testing.T) {
		var output []byte
		err := runGuestRecoveryCommand(t.Context(), "/bin/sh", []string{"-c",
			"printf '%s\n' " + guestRecoveryReady + "; printf '\\000file\\377'"},
			nil, 2*time.Second, func(stream io.Reader) error {
				var err error
				output, err = io.ReadAll(stream)
				return err
			})
		if err != nil || !bytes.Equal(output, []byte{0, 'f', 'i', 'l', 'e', 255}) {
			t.Fatalf("read binary operation output: %q, %v", output, err)
		}
	})
	t.Run("startup timeout permits retry before output is read", func(t *testing.T) {
		read := false
		err := runGuestRecoveryCommand(t.Context(), "/bin/sh", []string{"-c", "exec sleep 30"}, nil,
			40*time.Millisecond, func(io.Reader) error { read = true; return nil })
		if !errors.Is(err, errGuestRecoveryBootTimeout) || read {
			t.Fatalf("startup timeout: output read=%v, error=%v", read, err)
		}
	})
	t.Run("startup timer stops once the appliance is ready", func(t *testing.T) {
		err := runGuestRecoveryCommand(t.Context(), "/bin/sh", []string{"-c",
			"printf '%s\n' " + guestRecoveryReady + "; sleep 1.2; printf ready"},
			nil, time.Second, func(stream io.Reader) error {
				output, err := io.ReadAll(stream)
				if string(output) != "ready" {
					t.Errorf("unexpected operation output %q", output)
				}
				return err
			})
		if err != nil {
			t.Fatal(err)
		}
	})
	t.Run("request cancellation does not permit retry", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		err := runGuestRecoveryCommand(ctx, "/bin/sh", []string{"-c", "exec sleep 30"}, nil,
			2*time.Second, func(io.Reader) error { t.Error("read canceled operation output"); return nil })
		if !errors.Is(err, context.Canceled) || errors.Is(err, errGuestRecoveryBootTimeout) {
			t.Fatalf("request cancellation: %v", err)
		}
	})
}

func TestGuestRecoverySoftwarePreferenceExpiresOnReboot(t *testing.T) {
	root := t.TempDir()
	cache, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()

	bootID := []byte("first-boot\n")
	if guestRecoveryPrefersSoftware(cache, bootID) {
		t.Fatal("a missing marker selected software")
	}
	rememberGuestRecoverySoftware(cache, bootID)
	if !guestRecoveryPrefersSoftware(cache, bootID) || guestRecoveryPrefersSoftware(cache, []byte("second-boot\n")) {
		t.Fatal("the preference must apply only to the same boot")
	}
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, bootID, 0600); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(root, guestRecoverySoftwareBoot)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, marker); err != nil {
		t.Fatal(err)
	}
	if guestRecoveryPrefersSoftware(cache, bootID) {
		t.Fatal("the preference followed a symlink")
	}
	rememberGuestRecoverySoftware(cache, []byte("second-boot\n"))
	if data, err := os.ReadFile(target); err != nil || !bytes.Equal(data, bootID) {
		t.Fatalf("the preference changed a linked file: %q, %v", data, err)
	}
}

func TestNativeBackupFileRecovery(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_BACKUP_FILES") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable Debian system with guestfish and Bubblewrap")
	}
	work := t.TempDir()
	tree := filepath.Join(work, "tree")
	documents := filepath.Join(tree, "documents")
	for _, dir := range []string{tree, documents} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	name := "notat æ\n2026.bin"
	data := []byte{0, 0xff, 1, 0, 'B', 'B', 'H', '\r', '\n'}
	if err := os.WriteFile(filepath.Join(documents, name), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(documents, "empty"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(name, filepath.Join(documents, "link")); err != nil {
		t.Fatal(err)
	}
	raw := filepath.Join(work, "source.raw")
	file, err := os.OpenFile(raw, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	err = file.Truncate(48 << 20)
	file.Close()
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if output, err := exec.CommandContext(ctx, "/usr/sbin/mkfs.ext4", "-F", "-q", "-d", tree, raw).CombinedOutput(); err != nil {
		t.Fatalf("format source disk: %v: %s", err, output)
	}
	point := recoveryTestPoint(t, work, raw)
	filesystems, err := ListBackupFilesystems(ctx, point)
	if err != nil || len(filesystems) != 1 || filesystems[0].Type != "ext4" {
		t.Fatalf("guest filesystem discovery: %+v, %v", filesystems, err)
	}
	device := filesystems[0].Device
	entries, err := ListBackupDirectory(ctx, point, device, "/documents")
	expected := []BackupDirectoryEntry{{Name: "empty"}, {Name: "link"}, {Name: name}}
	if err != nil || !reflect.DeepEqual(entries, expected) {
		t.Fatalf("guest directory listing: %+v, %v", entries, err)
	}
	target := filepath.Join(work, "restored.bin")
	assertRecoveredFile(t, point, device, "/documents/"+name, target, data)
	if _, err := RestoreLocalBackupFile(ctx, point, device, "/documents/empty", target); !errors.Is(err, os.ErrExist) {
		t.Fatalf("file recovery did not protect an occupied destination: %v", err)
	}
	failedTarget := filepath.Join(work, "rejected")
	if _, err := RestoreLocalBackupFile(ctx, point, device, "/documents/link", failedTarget); err == nil {
		t.Fatal("a symbolic link was recovered as a file")
	}
	if _, err := os.Stat(failedTarget); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a rejected target was published: %v", err)
	}
	if err := point.Verify(ctx); err != nil {
		t.Fatalf("file recovery changed the backup: %v", err)
	}
	if compute := os.Getenv("BBHYPER_TEST_BACKUP_COMPUTE"); compute != "" {
		if os.Getenv("BBHYPER_TEST_BACKUP_MOUNT") == "1" {
			t.Run("mount read-only", func(t *testing.T) {
				repositoryPath := filepath.Join(work, "repository")
				checkNativeBackupMount(t, compute, repositoryPath, point, "", device, filepath.Join("documents", name), data, "documents/link")
				repo, err := backup.OpenRepository(repositoryPath)
				if err != nil {
					t.Fatal(err)
				}
				defer repo.Close()
				chunked := writeChunkedRecoveryPoint(t, repo, point.Manifest.VMID, raw)
				history, err := repo.OpenPoint(chunked.Manifest.ID)
				if err != nil {
					t.Fatal(err)
				}
				defer history.Close()
				checkNativeBackupMount(t, compute, repositoryPath, history, "", device, filepath.Join("documents", name), data, "documents/link")
				t.Log("BBHYPER_QCOW2_AND_CHUNKED_BACKUP_MOUNTED_READ_ONLY")
			})
		}
		command := exec.CommandContext(ctx, compute, "backup", "restore-file", "--repository", filepath.Join(work, "repository"),
			"--id", point.Manifest.ID, "--expect-manifest", point.SHA256,
			"--device", device, "--path", "/documents/empty", "--target", filepath.Join(work, "empty.bin"))
		output, err := command.CombinedOutput()
		var receipt RecoveredFile
		if err != nil || json.Unmarshal(output, &receipt) != nil || receipt.Bytes != 0 ||
			receipt.SHA256 != fmt.Sprintf("%x", sha256.Sum256(nil)) {
			t.Fatalf("restore-file CLI: %v: %s", err, output)
		}
		if info, err := os.Stat(filepath.Join(work, "empty.bin")); err != nil || info.Size() != 0 || info.Mode().Perm() != 0600 {
			t.Fatalf("restore-file CLI did not create an empty private file: %v, %v", info, err)
		}
		t.Run("registered repository", func(t *testing.T) {
			repository := backup.ManagedRepository{ID: NewID(), Name: "Recovery fixture", Path: filepath.Join(work, "repository")}
			if err := backup.RegisterManagedRepository(repository); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Remove(filepath.Join(backup.ManagedRepositoriesDir, repository.ID+".json")) })
			source := []string{"--repository-id", repository.ID, "--id", point.Manifest.ID}
			manifest := []string{"--expect-manifest", point.SHA256}
			run := func(subcommand string, options ...string) ([]byte, error) {
				t.Helper()
				args := slices.Concat([]string{"backup", subcommand}, source, options)
				return exec.CommandContext(t.Context(), compute, args...).CombinedOutput()
			}
			output, err := run("filesystems", manifest...)
			var listed []BackupFilesystem
			if err != nil || json.Unmarshal(output, &listed) != nil || !reflect.DeepEqual(listed, filesystems) {
				t.Fatalf("registered filesystems: %v: %s", err, output)
			}
			output, err = run("browse", slices.Concat(manifest, []string{"--device", device, "--path", "/documents"})...)
			var entries []BackupDirectoryEntry
			if err != nil || json.Unmarshal(output, &entries) != nil || !reflect.DeepEqual(entries, expected) {
				t.Fatalf("registered directory: %v: %s", err, output)
			}
			target := filepath.Join(work, "registered.bin")
			fileArgs := []string{"--device", device, "--path", "/documents/" + name, "--target", target}
			wrongDigest := fmt.Sprintf("%x", sha256.Sum256([]byte("different recovery point")))
			for _, invalid := range [][]string{
				fileArgs,
				slices.Concat(fileArgs, []string{"--expect-manifest", wrongDigest}),
				slices.Concat(fileArgs, manifest, []string{"--repository", repository.Path}),
			} {
				if output, err := run("restore-file", invalid...); err == nil {
					t.Fatalf("unexpected recovery with invalid source: %s", output)
				}
				if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("invalid source published a file: %v", err)
				}
			}
			output, err = run("restore-file", slices.Concat(manifest, fileArgs)...)
			var restored RecoveredFile
			if err != nil || json.Unmarshal(output, &restored) != nil || restored.Bytes != int64(len(data)) ||
				restored.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
				t.Fatalf("registered file receipt: %v: %s", err, output)
			}
			if recovered, err := os.ReadFile(target); err != nil || !bytes.Equal(recovered, data) {
				t.Fatalf("registered file bytes differ: %x, %v", recovered, err)
			}
			if err := point.Verify(t.Context()); err != nil {
				t.Fatalf("registered file recovery changed the backup: %v", err)
			}
			backupSource := backup.VerificationRequest{RepositoryID: repository.ID, PointID: point.Manifest.ID, ManifestSHA256: point.SHA256}
			query := RecoveryDiskFileQuery{Backup: &backupSource, Action: "filesystems"}
			page, err := BrowseRecoveryDisk(t.Context(), query)
			if err != nil || !page.ValidFor(query) || !reflect.DeepEqual(page.Filesystems, filesystems) {
				t.Fatalf("backup file browser: %+v, %v", page, err)
			}
			query.Action, query.Device = "directory", device
			query.PathBase64 = base64.StdEncoding.EncodeToString([]byte("/documents"))
			page, err = BrowseRecoveryDisk(t.Context(), query)
			if err != nil || !page.ValidFor(query) || !reflect.DeepEqual(page.Entries, expected) {
				t.Fatalf("backup file browser directory: %+v, %v", page, err)
			}
			query.Action = "entry"
			query.PathBase64 = base64.StdEncoding.EncodeToString([]byte("/documents/" + name))
			page, err = BrowseRecoveryDisk(t.Context(), query)
			if err != nil || !page.ValidFor(query) || page.Kind != "file" {
				t.Fatalf("backup file browser entry: %+v, %v", page, err)
			}
			downloads := t.TempDir()
			if err := os.Chmod(downloads, 0700); err != nil {
				t.Fatal(err)
			}
			request := RecoveryDownloadRequest{ID: NewID(), Query: query}
			staged, err := prepareRecoveryDownload(t.Context(), downloads, request)
			if err != nil || !staged.Valid() || staged.RecoveredFile != restored {
				t.Fatalf("backup file preparation: %+v, %v", staged, err)
			}
			reader, receipt, err := openRecoveryDownload(downloads, staged.ID)
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			saved, err := io.ReadAll(reader)
			if err != nil || !bytes.Equal(saved, data) || receipt != staged {
				t.Fatalf("staged backup file bytes differ: %x, %+v, %v", saved, receipt, err)
			}
			stale := backupSource
			stale.ManifestSHA256 = wrongDigest
			request.ID, request.Query.Backup = NewID(), &stale
			if _, err := prepareRecoveryDownload(t.Context(), downloads, request); !errors.Is(err, backup.ErrIntegrity) {
				t.Fatalf("stale manifest was not rejected: %v", err)
			}
			if _, _, err := openRecoveryDownload(downloads, request.ID); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("failed recovery published a download: %v", err)
			}
			missing := backupSource
			missing.PointID = NewID()
			request.Query.Backup = &missing
			if _, err := prepareRecoveryDownload(t.Context(), downloads, request); !errors.Is(err, ErrRecoveryBackupPointMissing) {
				t.Fatalf("missing backup point was not identified: %v", err)
			}
			t.Run("chunked point", func(t *testing.T) {
				repo, err := backup.OpenRegisteredRepository(repository.ID)
				if err != nil {
					t.Fatal(err)
				}
				defer repo.Close()
				chunked := writeChunkedRecoveryPoint(t, repo, point.Manifest.VMID, raw)
				source := backup.VerificationRequest{RepositoryID: repository.ID, PointID: chunked.Manifest.ID, ManifestSHA256: chunked.SHA256}
				fileQuery := query
				fileQuery.Backup = &source
				result, err := prepareRecoveryDownload(t.Context(), downloads, RecoveryDownloadRequest{ID: NewID(), Query: fileQuery})
				if err != nil || result.RecoveredFile != restored {
					t.Fatalf("read a file from a chunked backup: %+v, %v", result, err)
				}
				file, _, err := openRecoveryDownload(downloads, result.ID)
				if err != nil {
					t.Fatal(err)
				}
				defer file.Close()
				content, err := io.ReadAll(file)
				if err != nil || !bytes.Equal(content, data) {
					t.Fatalf("chunked backup file bytes differ: %x, %v", content, err)
				}
			})
			if err := point.Verify(t.Context()); err != nil {
				t.Fatalf("backup file browser changed the backup: %v", err)
			}
		})
	}
}

func writeChunkedRecoveryPoint(t *testing.T, repository *backup.Repository, vmID, raw string) backup.RecoveryPoint {
	t.Helper()
	file, err := os.Open(raw)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	size := uint64(info.Size())
	id := NewID()
	stage, err := repository.Begin(id)
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()
	entry, err := stage.WriteChunkedDisk(t.Context(), vmID, size, file, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	point, err := stage.Seal(backup.Manifest{
		Version: backup.ChunkedVersion, ID: id, VMID: vmID, CreatedAt: time.Now().UTC(),
		Definition: []byte("{}"), VirtualBytes: size, Files: []backup.File{entry},
		ChunkedDisk: &backup.ChunkedDisk{Mode: backup.FullDiskBackup, StoredBytes: stage.ChunkedDiskStoredBytes()},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := stage.Publish(); err != nil {
		t.Fatal(err)
	}
	return point
}

func TestNativeBackupFileRecoveryFilesystems(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_BACKUP_FILES") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable Debian system with guestfish and Bubblewrap")
	}
	work := t.TempDir()
	raw := filepath.Join(work, "partitions.raw")
	const partitionSectors = 384 * 2048
	types := []string{"ntfs", "vfat", "exfat", "xfs", "btrfs", "ext4"}
	if err := os.WriteFile(raw, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(raw, int64((len(types)*partitionSectors+4096)*512)); err != nil {
		t.Fatal(err)
	}
	data := []byte("BBHyper recovery across guest filesystems\x00\xff\n")
	file := filepath.Join(work, "fixture.bin")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"--rw", "--format=raw", "-a", raw, "--", "run", ":", "part-init", "/dev/sda", "gpt"}
	for i := range types {
		first := 2048 + i*partitionSectors
		args = append(args, ":", "part-add", "/dev/sda", "p", strconv.Itoa(first), strconv.Itoa(first+partitionSectors-1))
	}
	const logicalVolume = "/dev/recovery_vg/files"
	args = append(args, ":", "pvcreate", "/dev/sda6", ":", "vgcreate", "recovery_vg", "/dev/sda6", ":", "lvcreate", "files", "recovery_vg", "256")
	wanted := make(map[string]string, len(types))
	for i, fs := range types {
		device := "/dev/sda" + strconv.Itoa(i+1)
		if i == len(types)-1 {
			device = logicalVolume
		}
		wanted[device] = fs
		args = append(args, ":", "mkfs", fs, device, ":", "mount", device, "/",
			":", "upload", file, "/fixture.bin", ":", "umount-all")
	}
	prepare := exec.CommandContext(t.Context(), guestfish, args...)
	prepare.Env = append(os.Environ(), "LIBGUESTFS_BACKEND=direct", "LC_ALL=C")
	if output, err := prepare.CombinedOutput(); err != nil {
		t.Fatalf("prepare filesystem fixture: %v: %s", err, output)
	}
	point := recoveryTestPoint(t, work, raw)
	filesystems, err := ListBackupFilesystems(t.Context(), point)
	if err != nil {
		t.Fatal(err)
	}
	for _, fs := range filesystems {
		if kind, known := wanted[fs.Device]; known && kind == fs.Type {
			t.Run(kind, func(t *testing.T) {
				files, err := ListBackupDirectory(t.Context(), point, fs.Device, "/")
				if err != nil || !slices.Contains(files, BackupDirectoryEntry{Name: "fixture.bin"}) {
					t.Fatalf("guest directory listing on %s: %+v, %v", fs.Device, files, err)
				}
				assertRecoveredFile(t, point, fs.Device, "/fixture.bin", filepath.Join(work, kind+".bin"), data)
			})
			delete(wanted, fs.Device)
		}
	}
	if len(wanted) != 0 {
		t.Fatalf("guest filesystem discovery missed %+v in %+v", wanted, filesystems)
	}
	if err := point.Verify(t.Context()); err != nil {
		t.Fatalf("file recovery changed the multi-filesystem backup: %v", err)
	}
}

func recoveryTestPoint(t *testing.T, work, raw string) *backup.Point {
	t.Helper()
	return recoveryTestPointWithAdapters(t, work, raw, "")
}

func recoveryTestPointWithAdapters(t *testing.T, work, raw string, adapters VMAdditionalNetworkAdapters) *backup.Point {
	t.Helper()
	return recoveryTestPointWithDefinition(t, work, raw, func(vm *Definition) { vm.SetAdditionalNetworkAdapters(adapters) })
}

func recoveryTestPointWithDefinition(t *testing.T, work, raw string, configure func(*Definition)) *backup.Point {
	t.Helper()
	ctx := t.Context()
	repositoryPath := filepath.Join(work, "repository")
	if err := os.Mkdir(repositoryPath, 0700); err != nil {
		t.Fatal(err)
	}
	if err := backup.Initialize(repositoryPath); err != nil {
		t.Fatal(err)
	}
	repository, err := backup.OpenRepository(repositoryPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(repository.Close)
	pointID := NewID()
	stage, err := repository.Begin(pointID)
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()
	disk, err := ConvertDisk(ctx, raw, "raw", stage.DiskPath())
	if err != nil {
		t.Fatal(err)
	}
	entry, err := stage.Fingerprint(ctx, backup.DiskName)
	if err != nil {
		t.Fatal(err)
	}
	vm := Definition{Version: Version, ID: NewID(), Name: "Recovery fixture", VCPUs: 1, MemoryMiB: 384,
		ImportedDisk: ImportedDisk{SourceFormat: "raw", VirtualBytes: disk.VirtualBytes, Request: entry.SHA256}}
	vm.DiskGiB = vm.ImportedDisk.sizeGiB()
	configure(&vm)
	definition, err := json.Marshal(vm)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stage.Seal(backup.Manifest{
		Version: backup.Version, ID: pointID, VMID: vm.ID, CreatedAt: time.Now().UTC(),
		Definition: definition, VirtualBytes: disk.VirtualBytes, Files: []backup.File{entry},
	}); err != nil {
		t.Fatal(err)
	}
	if err := stage.Publish(); err != nil {
		t.Fatal(err)
	}
	point, err := repository.OpenPoint(pointID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(point.Close)
	return point
}

func assertRecoveredFile(t *testing.T, point *backup.Point, device, source, target string, data []byte) {
	t.Helper()
	receipt, err := RestoreLocalBackupFile(t.Context(), point, device, source, target)
	if err != nil || receipt.Bytes != int64(len(data)) || receipt.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
		t.Fatalf("file recovery: %+v, %v", receipt, err)
	}
	if recovered, err := os.ReadFile(target); err != nil || !bytes.Equal(recovered, data) {
		t.Fatalf("recovered bytes differ: %x, %v", recovered, err)
	}
}
