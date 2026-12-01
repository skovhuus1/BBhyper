package media

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/compute-engine"
)

func TestOwnedISOCacheCleanup(t *testing.T) {
	image := make([]byte, 20*2048)
	copy(image[16*2048+1:], "CD001")
	sum := fmt.Sprintf("%x", sha256.Sum256(image))
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(image)
	}))
	defer server.Close()
	request := Request{URL: "https://mirror.example.test/test.iso", SHA256: sum, Temporary: true}
	report := func(Progress) error { return nil }
	allow := func() (CacheDisposition, error) { return "", nil }
	setup := func(t *testing.T) (*Downloader, CacheReference, string) {
		t.Helper()
		base := t.TempDir()
		pipeline := testDownloader(t, base, server)
		result, err := pipeline.Download(t.Context(), compute.NewID(), request, report)
		ref := CacheReference{ID: result.CacheID, SHA256: result.SHA256}
		path := filepath.Join(base, compute.MediaCacheName, sum+".iso")
		if err != nil || !ref.Valid() || !ref.Matches(path) || result.Policy != Temporary || result.Reused {
			t.Fatalf("a new cache object was not registered: %v, %v", result, err)
		}
		// Reopen a downloader so the test cannot rely on in-memory ownership.
		return testDownloader(t, base, server), ref, path
	}
	t.Run("protected until release, then replayable cleanup", func(t *testing.T) {
		pipeline, ref, path := setup(t)
		reused, err := pipeline.Download(t.Context(), compute.NewID(), request, report)
		if err != nil || reused.CacheID != ref.ID || !reused.Reused {
			t.Fatalf("a shared cache reference changed: %v, %v", reused, err)
		}
		pipeline.download.Lock()
		if state, err := pipeline.CleanupCache(t.Context(), ref, allow); err != (Error{Code: "host_busy"}) || state != "" {
			t.Errorf("cleanup raced with a download: %s, %v", state, err)
		}
		pipeline.download.Unlock()
		inUse := func() (CacheDisposition, error) { return CacheInUse, nil }
		if state, err := pipeline.CleanupCache(t.Context(), ref, inUse); state != CacheInUse || err != nil || !ref.Matches(path) {
			t.Fatalf("active ISO was not preserved: %s, %v", state, err)
		}
		if state, err := pipeline.CleanupCache(t.Context(), ref, allow); state != CacheRemoved || err != nil {
			t.Fatalf("cache was not removed: %s, %v", state, err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("removed ISO is still present: %v", err)
		}
		if state, err := pipeline.CleanupCache(t.Context(), ref, allow); state != CacheAbsent || err != nil {
			t.Fatalf("cleanup did not replay safely: %s, %v", state, err)
		}
		next, err := pipeline.Download(t.Context(), compute.NewID(), request, report)
		if err != nil || !compute.ValidID(next.CacheID) || next.CacheID == ref.ID {
			t.Fatalf("redownload did not create an independent cache object: %v, %v", next, err)
		}
		if state, err := pipeline.CleanupCache(t.Context(), ref, allow); state != CacheRetained || err != nil {
			t.Fatalf("old cleanup was able to remove the new download: %s, %v", state, err)
		}
	})
	t.Run("permanent link protects the inode", func(t *testing.T) {
		pipeline, ref, path := setup(t)
		permanent := request
		permanent.Name, permanent.Temporary = "kept.iso", false
		result, err := pipeline.Download(t.Context(), compute.NewID(), permanent, report)
		if err != nil || !result.Reused || result.Policy != Permanent || result.CacheID != "" {
			t.Fatalf("keep did not promote cache: %v, %v", result, err)
		}
		if state, err := pipeline.CleanupCache(t.Context(), ref, allow); state != CacheRetained || err != nil || !ref.Matches(path) {
			t.Fatalf("permanent link did not protect the cache: %s, %v", state, err)
		}
		library, err := os.ReadFile(filepath.Join(pipeline.directory, permanent.Name))
		if err != nil || sha256.Sum256(library) != sha256.Sum256(image) {
			t.Fatalf("permanent ISO changed: %v", err)
		}
	})
	t.Run("explicit pin survives a new downloader", func(t *testing.T) {
		pipeline, ref, path := setup(t)
		wrong := ref
		wrong.ID = compute.NewID()
		if err := wrong.Pin(path); err == nil {
			t.Fatal("an unrelated cache generation accepted a pin")
		}
		for range 2 {
			if err := ref.Pin(path); err != nil {
				t.Fatal(err)
			}
		}
		another := testDownloader(t, pipeline.directory, server)
		if state, err := another.CleanupCache(t.Context(), ref, allow); state != CacheRetained || err != nil || !ref.Matches(path) {
			t.Fatalf("pinned ISO was not retained: %s, %v", state, err)
		}
		result, err := another.Download(t.Context(), compute.NewID(), request, report)
		if err != nil || !result.Reused || result.CacheID != ref.ID {
			t.Fatalf("pinned cache could not be reused: %v, %v", result, err)
		}
	})
	t.Run("unowned, replaced and edited files are preserved", func(t *testing.T) {
		pipeline, ref, path := setup(t)
		original, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		var marker [512]byte
		size, err := unix.Getxattr(path, ownerAttribute, marker[:])
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path, path+".outside-cleanup"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, image, 0644); err != nil {
			t.Fatal(err)
		}
		if result, err := pipeline.Download(t.Context(), compute.NewID(), request, report); err != nil || result.CacheID != "" || !result.Reused {
			t.Fatalf("an existing file was claimed on reuse: %v, %v", result, err)
		}
		if err := os.Chtimes(path, original.ModTime(), original.ModTime()); err != nil {
			t.Fatal(err)
		}
		if err := unix.Setxattr(path, ownerAttribute, marker[:size], unix.XATTR_CREATE); err != nil {
			t.Fatal(err)
		}
		if state, err := pipeline.CleanupCache(t.Context(), ref, allow); state != CacheRetained || err != nil {
			t.Fatalf("copied ownership metadata was trusted: %s, %v", state, err)
		}
		if err := os.Rename(path+".outside-cleanup", path); err != nil {
			t.Fatal(err)
		}
		changed := original.ModTime().Add(time.Minute)
		if err := os.Chtimes(path, changed, changed); err != nil {
			t.Fatal(err)
		}
		if state, err := pipeline.CleanupCache(t.Context(), ref, allow); state != CacheRetained || err != nil {
			t.Fatalf("modified cache object was removed: %s, %v", state, err)
		}
	})
}

// The offline appliance test invokes this probe explicitly in its disposable guest.
func TestInstalledCacheProbe(t *testing.T) {
	directory, probe := os.Getenv("BBHYPER_CI_ISO_STORE"), os.Getenv("BBHYPER_CI_ISO_PROBE")
	if directory == "" || probe == "" {
		t.Skip("run inside the disposable offline test appliance")
	}
	image, err := os.ReadFile(probe)
	if err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(image))
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(image)
	}))
	defer server.Close()
	pipeline := testDownloader(t, directory, server)
	result, err := pipeline.Download(t.Context(), compute.NewID(), Request{
		URL: "https://mirror.example.test/cached-probe.iso", SHA256: digest, Temporary: true,
	}, func(Progress) error { return nil })
	ref := CacheReference{ID: result.CacheID, SHA256: digest}
	if err != nil || !result.Verified || result.Reused || !ref.Matches(filepath.Join(directory, compute.MediaCacheName, digest+".iso")) {
		t.Fatalf("the installed appliance did not create an owned ISO: %v, %v", result, err)
	}
}
