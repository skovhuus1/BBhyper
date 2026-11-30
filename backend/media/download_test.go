package media

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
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
}

func TestPublicDownloadScope(t *testing.T) {
	for _, address := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "100.64.0.1", "::ffff:192.168.1.1", "fd00::1"} {
		if publicIP(netip.MustParseAddr(address)) {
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
