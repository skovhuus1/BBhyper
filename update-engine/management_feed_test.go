package update

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestManagementDistribution(t *testing.T) {
	release, key, files := gitHubReleaseFixture(t, "1.2.0-dev.2", "development", 10)
	keys := []ed25519.PublicKey{key}
	var lookups atomic.Int32
	var corrupt atomic.Bool
	source := gitHubFixture(t, "private-fixture", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private-fixture" {
			t.Error("missing server credential")
		}
		if r.URL.Path == "/repos/example/BBHyper/releases" {
			lookups.Add(1)
			_ = json.NewEncoder(w).Encode([]gitHubRelease{release})
			return
		}
		if corrupt.Load() && strings.HasSuffix(r.URL.Path, "/12") {
			_, _ = w.Write(make([]byte, len(files[12])))
			return
		}
		writeGitHubAsset(t, w, r, files)
	}))
	api := DistributionAPI(source, keys, func(string) string { return "Release notes" })
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("customer needed credentials")
		}
		api.ServeHTTP(w, r)
	}))
	defer server.Close()
	client, err := NewManagementFeed(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.client.Transport = server.Client().Transport
	policy := Policy{InstalledVersion: "1.2.0-dev.1", Channel: "development"}
	ctx := t.Context()
	candidate, err := client.Check(ctx, policy, keys)
	if err != nil || candidate == nil || candidate.Notes != "Release notes" {
		t.Fatal(candidate, err)
	}
	if _, err = client.Check(ctx, policy, []ed25519.PublicKey{make([]byte, 32)}); err == nil {
		t.Fatal("untrusted key accepted")
	}
	if next, err := client.Check(ctx, Policy{InstalledVersion: "1.2.0-dev.2", Channel: "development"}, keys); err != nil || next != nil {
		t.Fatal("same version offered")
	}
	cache := filepath.Join(t.TempDir(), "cache")
	if _, err = client.Fetch(ctx, cache, policy, keys, strings.Repeat("b", 64)); !errors.Is(err, ErrReleaseChanged) {
		t.Fatal(err)
	}
	corrupt.Store(true)
	if _, err = client.Fetch(ctx, cache, policy, keys, candidate.ID); err == nil {
		t.Fatal("bad package accepted")
	}
	corrupt.Store(false)
	if staged, err := client.Fetch(ctx, cache, policy, keys, candidate.ID); err != nil || staged == nil || staged.ID != candidate.ID {
		t.Fatal(err)
	}
	if lookups.Load() != 1 {
		t.Fatal("not cached")
	}
	for _, path := range []string{"unknown/latest", "development/latest?url=https://example.org", "development/packages/123", "development/packages/" + strings.Repeat("c", 64)} {
		w := httptest.NewRecorder()
		api.ServeHTTP(w, httptest.NewRequest("GET", feedPath+path, nil))
		if w.Code < 400 {
			t.Fatal(path)
		}
	}
	for _, bad := range []string{"http://example.org", "https://u@example.org", "https://example.org/other", "https://example.org?q=x"} {
		if _, err := NewManagementFeed(bad); err == nil {
			t.Fatal(bad)
		}
	}
}
