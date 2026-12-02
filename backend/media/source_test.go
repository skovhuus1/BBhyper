package media

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"virtualization-platform/compute-engine"
)

func TestApprovedISOSourceCredentialsStayAtTheirOrigin(t *testing.T) {
	image := make([]byte, 20*2048)
	copy(image[16*2048+1:], "CD001")
	var requests atomic.Int32
	var otherRequests atomic.Int32
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherRequests.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer other.Close()
	source := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/off-origin.iso":
			http.Redirect(w, r, other.URL+"/private.iso", http.StatusFound)
		case "/start.iso":
			http.Redirect(w, r, "/private.iso", http.StatusFound)
		case "/private.iso":
			user, secret, basic := r.BasicAuth()
			if !(basic && user == "reader" && secret == "fixture-password") && r.Header.Get("Authorization") != "Bearer fixture-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write(image)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer source.Close()
	address, err := url.Parse(source.URL)
	if err != nil {
		t.Fatal(err)
	}
	d, err := NewDownloaderWithApprovedOrigins(t.TempDir(), "https://mirror.example.test:443")
	if err != nil {
		t.Fatal(err)
	}
	d.approvedClient.Transport = fixtureTransport{source.Client().Transport, address}
	report := func(Progress) error { return nil }
	request := Request{URL: "https://different.example.test/blocked.iso", Auth: &SourceAuth{Kind: "bearer", Secret: "fixture-token"}}
	if _, err := d.Download(t.Context(), compute.NewID(), request, report); !errors.Is(err, Error{Code: "iso_source_unapproved"}) || requests.Load() != 0 {
		t.Fatalf("unapproved credentials were not refused before the request: %v", err)
	}
	request.URL = "https://mirror.example.test/off-origin.iso"
	if _, err := d.Download(t.Context(), compute.NewID(), request, report); !errors.Is(err, Error{Code: "iso_source_redirect"}) || otherRequests.Load() != 0 || requests.Load() != 1 {
		t.Fatalf("off-origin redirect was not refused: %v, source %d, target %d", err, requests.Load(), otherRequests.Load())
	}
	request.URL = "https://mirror.example.test/start.iso"
	result, err := d.Download(t.Context(), compute.NewID(), request, report)
	if err != nil || result.Policy != Permanent || !ValidChecksum(result.SHA256) || requests.Load() != 3 {
		t.Fatalf("same-origin authenticated redirect: %+v, %v, requests %d", result, err, requests.Load())
	}
	request.URL, request.Name = "https://mirror.example.test/private.iso", "basic.iso"
	request.Auth = &SourceAuth{Kind: "basic", Username: "reader", Secret: "fixture-password"}
	id := compute.NewID()
	if _, err := d.Download(t.Context(), id, request, report); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(d.directory, request.Name))
	if err != nil || !bytes.Equal(data, image) {
		t.Fatalf("downloaded bytes differ: %v", err)
	}
	receipt, err := os.ReadFile(filepath.Join(d.directory, incomingDirectory, id+".json"))
	if err != nil || bytes.Contains(receipt, []byte(request.Auth.Secret)) || bytes.Contains(receipt, []byte(request.Auth.Username)) {
		t.Fatalf("receipt exposed ISO credentials: %v", err)
	}
	request.Name = "wrong.iso"
	request.Auth.Secret = "wrong"
	if _, err := d.Download(t.Context(), compute.NewID(), request, report); !errors.Is(err, Error{Code: "iso_source_denied"}) {
		t.Fatalf("unexpected result with wrong credentials: %v", err)
	}
}

func TestApprovedISOSourceNetworkScope(t *testing.T) {
	for _, address := range []string{"127.0.0.1", "169.254.169.254", "100.64.0.1", "fe80::1", "::ffff:127.0.0.1"} {
		if privateSourceIP(netip.MustParseAddr(address)) {
			t.Errorf("special-use address accepted: %s", address)
		}
	}
	for _, address := range []string{"10.20.30.40", "192.168.10.1", "::ffff:172.16.0.1", "fd00::1"} {
		if !privateSourceIP(netip.MustParseAddr(address)) || PublicIP(netip.MustParseAddr(address)) {
			t.Errorf("private address has unexpected policy: %s", address)
		}
	}
	for _, entry := range []string{"https://127.0.0.1", "http://mirror.example.test", "https://mirror.example.test/path",
		"https://mirror.example.test?token=fixture", "https://reader@mirror.example.test", "https://mirror.example.test:70000"} {
		if _, err := NewDownloaderWithApprovedOrigins(t.TempDir(), entry); err == nil {
			t.Errorf("invalid HTTPS origin accepted: %s", entry)
		}
	}
	d := NewDownloader(t.TempDir())
	request := Request{URL: "https://10.20.30.40/fixture.iso"}
	if _, err := d.Download(t.Context(), compute.NewID(), request, func(Progress) error { return nil }); !errors.Is(err, Error{Code: "iso_source_blocked"}) {
		t.Fatalf("ordinary download could reach private network: %v", err)
	}
}
