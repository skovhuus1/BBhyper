//go:build linux

package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"virtualization-platform/compute-engine"
	"virtualization-platform/storage-engine"
)

func TestNativeManagedISODatastore(t *testing.T) {
	uuid := os.Getenv("BBHYPER_TEST_MANAGED_ISO_DATASTORE_UUID")
	fixture := os.Getenv("BBHYPER_TEST_MANAGED_ISO_IMAGE")
	if uuid == "" || fixture == "" || os.Geteuid() != 0 {
		t.Skip("requires a disposable BBHyper node, the UUID of its test ext4 disk and a bootable serial ISO fixture")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	image, err := os.ReadFile(fixture)
	if err != nil || len(image) > UploadChunkBytes {
		t.Fatalf("read serial ISO fixture: %d bytes, %v", len(image), err)
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(image))
	inventory, err := storage.ListLocalDatastores(ctx)
	if err != nil {
		t.Fatal(err)
	}
	candidate := slices.IndexFunc(inventory.Importable, func(disk storage.LocalDatastoreImport) bool {
		return disk.UUID == uuid
	})
	if candidate < 0 {
		t.Fatalf("the disposable filesystem %s is not importable: %+v", uuid, inventory)
	}
	name := "iso-test-" + compute.NewID()[:8]
	plan := storage.LocalDatastorePlan{Name: name, Disk: inventory.Importable[candidate].ZFSPoolDiskRef}
	registered, err := storage.ImportLocalDatastore(ctx, compute.NewID(), plan, uuid)
	if err != nil || registered.UUID != uuid {
		t.Fatalf("import ext4 datastore: %+v, %v", registered, err)
	}
	choices, err := storage.LocalISOStores()
	if err != nil || !slices.ContainsFunc(choices, func(store storage.LocalISOStore) bool {
		return store.ID == uuid && store.Name == name && store.Backing != nil
	}) {
		t.Fatalf("the selected physical datastore is missing: %+v, %v", choices, err)
	}

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(image)
	}))
	defer server.Close()
	legacy := t.TempDir()
	downloader := testDownloader(t, legacy, server)
	request := Request{URL: "https://mirror.example.test/bbh-probe.iso", SHA256: hash, Temporary: true, StorageID: uuid}
	downloadID := compute.NewID()
	download, err := downloader.Download(ctx, downloadID, request, func(Progress) error { return nil })
	if err != nil || !download.MatchesChecksums(hash, "") || download.StorageID != uuid ||
		download.Policy != Temporary || !compute.ValidID(download.CacheID) {
		t.Fatalf("download to the selected datastore: %+v, %v", download, err)
	}
	wantFile := func(path string) {
		t.Helper()
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, image) {
			t.Fatalf("expected the verified ISO at %q: %v", path, err)
		}
	}
	physical := filepath.Join("/mnt/bbhyper-backup-volumes", name, ".bbhyper-iso")
	cached := filepath.Join(physical, compute.MediaCacheName, hash+".iso")
	wantFile(cached)

	uploadID := compute.NewID()
	owner := UploadOwner{Organization: compute.NewID(), User: compute.NewID()}
	const permanent = "uploaded-probe.iso"
	if _, err := downloader.ManageUpload(ctx, uploadID, owner, UploadRequest{
		Action: "begin", Name: permanent, Size: int64(len(image)), SHA256: hash, StorageID: uuid,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := downloader.AppendUploadAt(ctx, uploadID, owner, uuid, 0, image); err != nil {
		t.Fatal(err)
	}
	uploaded, err := downloader.ManageUpload(ctx, uploadID, owner, UploadRequest{Action: "finish", StorageID: uuid})
	if err != nil || uploaded.Result == nil || uploaded.Result.StorageID != uuid || !uploaded.Result.MatchesChecksums(hash, "") {
		t.Fatalf("finish upload to the selected datastore: %+v, %v", uploaded, err)
	}
	wantFile(filepath.Join(physical, permanent))
	if entries, err := os.ReadDir(legacy); err != nil || len(entries) != 0 {
		t.Fatalf("the default library was touched: %v, %v", entries, err)
	}
	library, err := compute.BrowseISO(ctx, compute.ISOLibraryRequest{Store: "local-iso-" + uuid})
	index := slices.IndexFunc(library.Entries, func(entry compute.ISOEntry) bool {
		return entry.Name == permanent && !entry.Directory
	})
	if err != nil || index < 0 {
		t.Fatalf("the uploaded ISO is missing from its library: %+v, %v", library, err)
	}
	if err := storage.DetachLocalDatastore(ctx, name, uuid); !errors.Is(err, storage.ErrLocalDatastoreInUse) {
		t.Fatalf("datastore containing ISO files was not protected: %v", err)
	}

	vm := compute.Definition{Version: compute.Version, ID: compute.NewID(), Name: "ISO storage boot probe",
		VCPUs: 1, MemoryMiB: 192, DiskGiB: 1, ISO: download.Name, ISOSHA256: download.SHA256,
		ISOTemporary: true, ISOStorageID: uuid, ISOCacheID: download.CacheID}
	if err := compute.Save(compute.DefinitionsDir, vm); err != nil {
		t.Fatal(err)
	}
	unit := "bbhyper-vm@" + vm.ID + ".service"
	t.Cleanup(func() {
		_ = exec.Command("systemctl", "stop", unit).Run()
		_ = exec.Command("systemctl", "clean", "--what=state", unit).Run()
		if err := os.Remove(filepath.Join(compute.DefinitionsDir, vm.ID+".json")); err != nil {
			t.Error(err)
		}
	})
	if err := compute.Start(ctx, vm.ID); err != nil {
		output, _ := exec.CommandContext(ctx, "journalctl", "--no-pager", "-u", unit).CombinedOutput()
		t.Log(string(output))
		t.Fatal(err)
	}
	serial, err := (&net.Dialer{}).DialContext(ctx, "unix", compute.SerialSocketPath(vm.ID))
	if err != nil {
		t.Fatal(err)
	}
	if err := serial.SetReadDeadline(time.Now().Add(20 * time.Second)); err != nil {
		serial.Close()
		t.Fatal(err)
	}
	marker := make([]byte, 12)
	_, probeErr := io.ReadFull(serial, marker)
	serial.Close()
	if probeErr != nil || !bytes.Contains(marker, []byte("BBH!")) {
		t.Fatalf("the VM did not boot from the selected ISO: %q, %v", marker, probeErr)
	}
	if state, err := compute.EjectInstallation(ctx, vm); err != nil || !state.Running {
		t.Fatalf("eject the selected ISO: %+v, %v", state, err)
	}
	if err := compute.RecordInstallationFinished(compute.DefinitionsDir, vm); err != nil {
		t.Fatal(err)
	}
	result, err := downloader.CleanupCache(ctx, CacheReference{
		ID: download.CacheID, SHA256: download.SHA256, StorageID: uuid,
	}, func() (CacheDisposition, error) {
		current, err := compute.Load(compute.DefinitionsDir, vm.ID)
		if err != nil {
			return "", err
		}
		if current.ISO != "" || current.FinishedInstallation != vm.AttachedISO() || current.FinishedCacheID != download.CacheID {
			return CacheRetained, nil
		}
		return "", nil
	})
	if err != nil || result != CacheRemoved {
		t.Fatalf("cleanup of the verified temporary ISO: %s, %v", result, err)
	}
	if _, err := os.Stat(cached); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the temporary ISO is still present: %v", err)
	}
	wantFile(filepath.Join(physical, permanent))

	if err := downloader.WithLibraryDeletion(func() error {
		removed, err := compute.RemoveLibraryISO(ctx, library.Entries[index].ISO, func(os.FileInfo) error { return nil })
		if err == nil && !removed {
			return errors.New("the permanent ISO was not removed")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	receiptPaths := []string{
		filepath.Join(physical, uploadPath(uploadID, ".json")),
		filepath.Join(physical, compute.MediaCacheName, incomingDirectory, downloadID+".json"),
	}
	receipts := make([][]byte, len(receiptPaths))
	for i, path := range receiptPaths {
		record, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		receipts[i] = record
	}
	pendingID := compute.NewID()
	if _, err := downloader.ManageUpload(ctx, pendingID, owner, UploadRequest{
		Action: "begin", Name: "pending-probe.iso", Size: int64(len(image)), SHA256: hash, StorageID: uuid,
	}); err != nil {
		t.Fatal(err)
	}
	if err := storage.DetachLocalDatastore(ctx, name, uuid); !errors.Is(err, storage.ErrLocalDatastoreInUse) {
		t.Fatalf("the unfinished upload did not prevent detachment: %v", err)
	}
	if _, err := downloader.ManageUpload(ctx, pendingID, owner, UploadRequest{Action: "cancel", StorageID: uuid}); err != nil {
		t.Fatal(err)
	}

	_, closeWriter, err := storage.OpenLocalISOStoreForWrite(uuid)
	if err != nil {
		t.Fatal(err)
	}
	blocked := storage.DetachLocalDatastore(ctx, name, uuid)
	closeWriter()
	if !errors.Is(blocked, storage.ErrLocalDatastoreInUse) {
		t.Fatalf("an active ISO writer did not prevent detachment: %v", blocked)
	}
	if err := storage.DetachLocalDatastore(ctx, name, uuid); err != nil {
		t.Fatalf("completed ISO transfer receipts prevented detachment: %v", err)
	}
	if directory, err := storage.OpenLocalISOStore(uuid); err == nil {
		directory.Close()
		t.Fatal("the ISO store was still openable after detachment")
	}

	inventory, err = storage.ListLocalDatastores(ctx)
	if err != nil {
		t.Fatal(err)
	}
	candidate = slices.IndexFunc(inventory.Importable, func(disk storage.LocalDatastoreImport) bool {
		return disk.UUID == uuid
	})
	if candidate < 0 {
		t.Fatal("the detached filesystem is no longer importable")
	}
	plan.Disk = inventory.Importable[candidate].ZFSPoolDiskRef
	if _, err := storage.ImportLocalDatastore(ctx, compute.NewID(), plan, uuid); err != nil {
		t.Fatalf("reimport the detached disk: %v", err)
	}
	for i, path := range receiptPaths {
		if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, receipts[i]) {
			t.Fatalf("the receipt %s did not survive detachment and reimport: %v", path, err)
		}
	}
}

// Run inside the installed disposable VM, alongside the permanent upload.
// Catalog and manual sources use Download; peer transfers use PullPeerISOTo.
func TestInstalledSelectedISOSources(t *testing.T) {
	id := os.Getenv("BBHYPER_CI_SELECTED_STORE")
	if id == "" {
		t.Skip("requires installed CiStore")
	}
	ctx := t.Context()
	file := os.Getenv("BBHYPER_CI_ISO_PROBE")
	original, err := os.ReadFile(file)
	if err != nil || len(original) == 0 {
		t.Fatal("missing probe", err)
	}
	root := "/mnt/bbhyper-backup-volumes/CiStore/.bbhyper-iso"
	if filepath.Dir(file) != root || !compute.ValidID(id) {
		t.Fatal("wrong fixture")
	}
	for _, kind := range []string{"url", "catalog", "peer"} {
		t.Run(kind, func(t *testing.T) {
			image := append(bytes.Clone(original), make([]byte, 2048)...)
			copy(image[len(original):], kind)
			sum := fmt.Sprintf("%x", sha256.Sum256(image))
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.ServeContent(w, r, "probe.iso", time.Time{}, bytes.NewReader(image))
			}))
			defer server.Close()
			fallback := t.TempDir()
			d := testDownloader(t, fallback, server)
			get := func(store string) (Result, error) {
				progress := func(Progress) error { return nil }
				if kind == "peer" {
					return d.PullPeerISOTo(ctx, compute.NewID(), "ci-peer.iso", sum, server.URL+"/ci-peer.iso", store, server.Client(), progress)
				}
				req := Request{Name: "ci-" + kind + ".iso", URL: "https://mirror.example.test/ci-" + kind + ".iso", Temporary: true, StorageID: store}
				req.SHA256 = sum
				if kind == "catalog" {
					req.SHA512 = fmt.Sprintf("%x", sha512.Sum512(image))
				}
				return d.Download(ctx, compute.NewID(), req, progress)
			}
			if _, err := get(compute.NewID()); err == nil {
				t.Fatal("unknown store accepted")
			}
			result, err := get(id)
			if err != nil || !result.Verified || result.StorageID != id || result.SHA256 != sum || result.Policy != Temporary || !compute.ValidID(result.CacheID) {
				t.Fatal(result, err)
			}
			path := filepath.Join(root, compute.MediaCacheName, sum+".iso")
			if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, image) {
				t.Fatal("wrong bytes", err)
			}
			reused, err := get(id)
			if err != nil || !reused.Reused || reused.CacheID != result.CacheID {
				t.Fatal("cache not reused", reused, err)
			}
			clean := func(state CacheDisposition) {
				got, err := d.CleanupCache(ctx, CacheReference{ID: result.CacheID, SHA256: sum, StorageID: id}, func() (CacheDisposition, error) { return state, nil })
				if err != nil || got != state && !(state == "" && got == CacheRemoved) {
					t.Fatal(got, err)
				}
			}
			clean(CacheInUse)
			if _, err := os.Stat(path); err != nil {
				t.Fatal(err)
			}
			clean("")
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("temporary file remained", err)
			}
			if entries, err := os.ReadDir(fallback); err != nil || len(entries) != 0 {
				t.Fatal("fallback store modified", err)
			}
			if b, err := os.ReadFile(file); err != nil || !bytes.Equal(b, original) {
				t.Fatal("permanent upload changed", err)
			}
		})
	}
}
