package media

import (
	"bytes"
	"crypto/sha256"
	"crypto/sha512"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"virtualization-platform/compute-engine"
)

func TestDownloadResumesAndReusesVerifiedImage(t *testing.T) {
	image := make([]byte, 40*2048)
	copy(image[16*2048+1:], "CD001")
	sum := fmt.Sprintf("%x", sha256.Sum256(image))
	const first = 40000
	var resumed atomic.Bool
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", "\"fixture\"")
		if requests.Add(1) == 1 {
			w.Header().Set("Content-Length", fmt.Sprint(len(image)))
			_, _ = w.Write(image[:first])
			return
		}
		if r.Header.Get("Range") == fmt.Sprintf("bytes=%d-", first) && r.Header.Get("If-Range") == "\"fixture\"" {
			resumed.Store(true)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", first, len(image)-1, len(image)))
			w.Header().Set("Content-Length", fmt.Sprint(len(image)-first))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(image[first:])
			return
		}
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()
	dir := t.TempDir()
	request := Request{URL: "https://mirror.example.test/test.iso", SHA256: sum}
	job := compute.NewID()
	var received []int64
	progress := func(value Progress) error { received = append(received, value.Bytes); return nil }
	if _, err := testDownloader(t, dir, server).Download(t.Context(), job, request, progress); !errors.Is(err, Error{Code: "iso_transfer_interrupted"}) {
		t.Fatalf("interrupted transfer: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "test.iso")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial ISO was published: %v", err)
	}
	result, err := testDownloader(t, dir, server).Download(t.Context(), job, request, progress)
	if err != nil || !resumed.Load() || !result.Verified || result.Name != "test.iso" || result.SHA256 != sum ||
		!slices.Contains(received, int64(first)) {
		t.Fatalf("resumed transfer: %v, %v, progress %v", result, err, received)
	}
	contents, err := os.ReadFile(filepath.Join(dir, "test.iso"))
	if err != nil || !bytes.Equal(contents, image) {
		t.Fatalf("downloaded file differs: %v", err)
	}
	result, err = testDownloader(t, dir, server).Download(t.Context(), compute.NewID(), request, progress)
	if err != nil || !result.Reused || requests.Load() != 2 {
		t.Fatalf("verified file was not reused: %v, %v", result, err)
	}
	conflict := request
	conflict.SHA256 = fmt.Sprintf("%064d", 0)
	if _, err := testDownloader(t, dir, server).Download(t.Context(), compute.NewID(), conflict, progress); !errors.Is(err, Error{Code: "iso_conflict"}) {
		t.Fatalf("an existing file could be replaced: %v", err)
	}
}

func TestDownloadRejectsChecksumMismatch(t *testing.T) {
	image := make([]byte, 20*2048)
	copy(image[16*2048+1:], "CD001")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(image) }))
	defer server.Close()
	dir := t.TempDir()
	_, err := testDownloader(t, dir, server).Download(t.Context(), compute.NewID(), Request{
		URL: "https://mirror.example.test/test.iso", SHA256: fmt.Sprintf("%064d", 0),
	}, func(Progress) error { return nil })
	if !errors.Is(err, Error{Code: "iso_checksum"}) {
		t.Fatalf("unexpected result: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "test.iso")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unverified ISO was published: %v", err)
	}
	request := Request{URL: "https://mirror.example.test/test.iso", SHA256: fmt.Sprintf("%x", sha256.Sum256(image)),
		SHA512: fmt.Sprintf("%0128d", 0)}
	if _, err := testDownloader(t, dir, server).Download(t.Context(), compute.NewID(), request, func(Progress) error { return nil }); !errors.Is(err, Error{Code: "iso_checksum"}) {
		t.Fatalf("the correct SHA-256 bypassed SHA-512 verification: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "test.iso")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ISO with a mismatched SHA-512 was published: %v", err)
	}
}

func TestDownloadDoesNotPublishAFileWithoutItsRequiredSignature(t *testing.T) {
	if _, err := exec.LookPath("gpgv"); err != nil {
		t.Skip("gpgv executable is required for publisher signature checks")
	}
	image := make([]byte, 20*2048)
	copy(image[16*2048+1:], "CD001")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(image)
	}))
	defer server.Close()
	for _, publisher := range []struct{ file, signer string }{
		{"alpine-virt-3.24.4.sig", AlpineISOSigner},
		{"archlinux-2026.12.01.sig", ArchISOSigner},
	} {
		t.Run(publisher.file, func(t *testing.T) {
			signature, err := os.ReadFile(filepath.Join("testdata", publisher.file))
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			request := Request{
				URL: "https://mirror.example.test/test.iso", SHA256: fmt.Sprintf("%x", sha256.Sum256(image)),
				Signature: &PublisherSignature{Fingerprint: publisher.signer, OpenPGP: signature},
			}
			_, err = testDownloader(t, dir, server).Download(t.Context(), compute.NewID(), request, func(Progress) error { return nil })
			if !errors.Is(err, Error{Code: "iso_signature"}) {
				t.Fatalf("a correct checksum bypassed publisher signature verification: %v", err)
			}
			if _, err := os.Stat(filepath.Join(dir, "test.iso")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("ISO with a mismatched publisher signature was published: %v", err)
			}
		})
	}
}

func TestTemporaryDownloadPreservesLibraryAndSharesCache(t *testing.T) {
	image := make([]byte, 20*2048)
	copy(image[16*2048+1:], "CD001")
	sum := fmt.Sprintf("%x", sha256.Sum256(image))
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = w.Write(image)
	}))
	defer server.Close()
	dir := t.TempDir()
	old := slices.Clone(image)
	old[0] = 1
	library := filepath.Join(dir, "test.iso")
	if err := os.WriteFile(library, old, 0600); err != nil {
		t.Fatal(err)
	}
	pipeline := testDownloader(t, dir, server)
	sum512 := fmt.Sprintf("%x", sha512.Sum512(image))
	request := Request{URL: "https://mirror.example.test/test.iso", SHA256: sum, SHA512: sum512, Temporary: true}
	report := func(Progress) error { return nil }
	result, err := pipeline.Download(t.Context(), compute.NewID(), request, report)
	if err != nil || !result.MatchesChecksums(sum, sum512) || result.Reused || result.Policy != Temporary || result.Name != "test.iso" {
		t.Fatalf("cached download: %v, %v", result, err)
	}
	cache := filepath.Join(dir, compute.MediaCacheName, sum+".iso")
	got, err := os.ReadFile(cache)
	if err != nil || !bytes.Equal(got, image) {
		t.Fatalf("cache does not contain expected image: %v", err)
	}
	got, err = os.ReadFile(library)
	if err != nil || !bytes.Equal(got, old) {
		t.Fatalf("previous library file has changed: %v", err)
	}
	result, err = pipeline.Download(t.Context(), compute.NewID(), request, report)
	if err != nil || !result.Reused || !result.MatchesChecksums(sum, sum512) || result.Policy != Temporary || requests.Load() != 1 {
		t.Fatalf("new VM did not share existing cache: %v, %v", result, err)
	}
	keep := request
	keep.Name, keep.Temporary = "kept.iso", false
	result, err = pipeline.Download(t.Context(), compute.NewID(), keep, report)
	if err != nil || !result.Reused || !result.MatchesChecksums(sum, sum512) || result.Policy != Permanent || requests.Load() != 1 {
		t.Fatalf("cached image was not kept without a second transfer: %v, %v", result, err)
	}
	first, err := os.Stat(cache)
	if err != nil {
		t.Fatal(err)
	}
	second, err := os.Stat(filepath.Join(dir, keep.Name))
	if err != nil || !os.SameFile(first, second) {
		t.Fatalf("permanent import did not preserve the active cache file: %v", err)
	}
	// A matching library image can be mounted without creating another cached file.
	request.Name = "verified.iso"
	if err := os.WriteFile(filepath.Join(dir, request.Name), image, 0600); err != nil {
		t.Fatal(err)
	}
	result, err = pipeline.Download(t.Context(), compute.NewID(), request, report)
	if err != nil || !result.Reused || !result.MatchesChecksums(sum, sum512) || result.Policy != Permanent || requests.Load() != 1 {
		t.Fatalf("matching library image was not reused: %v, %v", result, err)
	}
}

func TestPublicDownloadScope(t *testing.T) {
	for _, address := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "100.64.0.1", "::ffff:192.168.1.1", "fd00::1"} {
		if PublicIP(netip.MustParseAddr(address)) {
			t.Errorf("non-public address accepted: %s", address)
		}
	}
	if _, err := (Request{URL: "http://example.test/test.iso"}).Normalize(); err == nil {
		t.Fatal("a cleartext URL was accepted")
	}
	if _, err := (Request{URL: "https://example.test/test.iso", Name: "../test.iso"}).Normalize(); err == nil {
		t.Fatal("a path was accepted as an ISO filename")
	}
}

type fixtureTransport struct {
	http.RoundTripper
	address *url.URL
}

func (t fixtureTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	mapped := request.Clone(request.Context())
	mapped.URL.Scheme, mapped.URL.Host = t.address.Scheme, t.address.Host
	return t.RoundTripper.RoundTrip(mapped)
}

func testDownloader(t *testing.T, dir string, server *httptest.Server) *Downloader {
	t.Helper()
	address, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return &Downloader{directory: dir, client: &http.Client{Transport: fixtureTransport{server.Client().Transport, address}}}
}
