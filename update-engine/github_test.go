package update

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestGitHubSelectsAndStagesSignedUpdate(t *testing.T) {
	beta9, oldKey, oldFiles := gitHubReleaseFixture(t, "1.2.0-beta.9", "beta", 10)
	beta10, key, files := gitHubReleaseFixture(t, "1.2.0-beta.10", "beta", 20)
	development, devKey, devFiles := gitHubReleaseFixture(t, "1.2.0-dev.1", "development", 30)
	var downloads atomic.Int32
	client := gitHubFixture(t, "fixture-read-token", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "release-assets.githubusercontent.com" {
			downloads.Add(1)
			if r.Header.Get("Authorization") != "" || r.Header.Get("Referer") != "" {
				t.Error("credentials or a referrer were sent to the asset CDN")
			}
			_, _ = w.Write(files[22])
			return
		}
		if r.Header.Get("Authorization") != "Bearer fixture-read-token" {
			t.Error("private GitHub API request was missing its scoped token")
		}
		switch r.URL.Path {
		case "/repos/example/BBHyper/releases":
			switch r.URL.Query().Get("page") {
			case "1":
				w.Header().Set("Link", `<https://api.github.com/repos/example/BBHyper/releases?page=2>; rel="next"`)
				draft := gitHubRelease{Tag: "v9.0.0-beta.1", Prerelease: true, Draft: true}
				_ = json.NewEncoder(w).Encode([]gitHubRelease{beta9, draft, development})
			case "2":
				_ = json.NewEncoder(w).Encode([]gitHubRelease{beta10})
			default:
				t.Error("unexpected release page")
				w.WriteHeader(http.StatusBadRequest)
			}
		case "/repos/example/BBHyper/releases/assets/22":
			if r.Header.Get("Accept") != gitHubAsset {
				t.Error("asset request did not ask for binary content")
			}
			http.Redirect(w, r, "https://release-assets.githubusercontent.com/release?signature=fixture", http.StatusFound)
		default:
			writeGitHubAsset(t, w, r, files, oldFiles, devFiles)
		}
	}))
	policy := Policy{InstalledVersion: "1.2.0-beta.2", Channel: "beta"}
	keys := []ed25519.PublicKey{key, oldKey, devKey}
	update, err := client.Check(t.Context(), policy, keys)
	if err != nil || update == nil || update.Manifest.Version != "1.2.0-beta.10" || update.Notes != "Release 1.2.0-beta.10" {
		t.Fatalf("unexpected approved release: %+v, %v", update, err)
	}
	if downloads.Load() != 0 {
		t.Fatal("checking updates downloaded the package")
	}
	cache := filepath.Join(t.TempDir(), "cache")
	badID := strings.Repeat("0", 64)
	if _, err := client.Fetch(t.Context(), cache, policy, keys, badID); err == nil || !strings.Contains(err.Error(), "has changed") {
		t.Fatalf("fetch was not pinned to the checked release: %v", err)
	}
	staged, err := client.Fetch(t.Context(), cache, policy, keys, update.ID)
	if err != nil || staged == nil || staged.Reused || staged.ID != update.ID {
		t.Fatalf("first fetch did not stage the approved release: %+v, %v", staged, err)
	}
	reused, err := client.Fetch(t.Context(), cache, policy, keys, update.ID)
	if err != nil || reused == nil || !reused.Reused || downloads.Load() != 1 {
		t.Fatalf("repeated fetch did not reuse the verified cache: %+v, %v", reused, err)
	}
	if data, err := os.ReadFile(filepath.Join(cache, update.ID, Package)); err != nil || string(data) != string(files[22]) {
		t.Fatalf("cache does not contain the signed package: %v", err)
	}
}

func TestGitHubAnonymousDistribution(t *testing.T) {
	release, key, files := gitHubReleaseFixture(t, "1.2.0-dev.2", "development", 10)
	client := gitHubFixture(t, "", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || !strings.HasPrefix(r.URL.Path, "/repos/example/Updates/") {
			t.Error("contacted source or used credentials")
			w.WriteHeader(403)
			return
		}
		if r.URL.Path == "/repos/example/Updates/releases" {
			_ = json.NewEncoder(w).Encode([]gitHubRelease{release})
			return
		}
		r.URL.Path = strings.Replace(r.URL.Path, "/Updates/", "/BBHyper/", 1)
		writeGitHubAsset(t, w, r, files)
	}))
	client.repository = "example/Updates"
	keys := []ed25519.PublicKey{key}
	policy := Policy{InstalledVersion: "1.2.0-dev.1", Channel: "development"}
	candidate, err := client.Check(t.Context(), policy, keys)
	if err != nil || candidate == nil {
		t.Fatal(err)
	}
	if staged, err := client.Fetch(t.Context(), filepath.Join(t.TempDir(), "cache"), policy, keys, candidate.ID); err != nil || staged == nil {
		t.Fatal(err)
	}
}

func TestGitHubRejectsUntrustedResponses(t *testing.T) {
	for _, mode := range []string{"untrusted manifest", "external redirect", "changed package", "oversized stream"} {
		t.Run(mode, func(t *testing.T) {
			release, key, files := gitHubReleaseFixture(t, "1.2.0", "stable", 10)
			var packageRequests atomic.Int32
			client := gitHubFixture(t, "", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Host != "api.github.com" || r.Header.Get("Authorization") != "" {
					t.Error("unexpected destination or authorization for the public API")
				}
				switch r.URL.Path {
				case "/repos/example/BBHyper/releases":
					_ = json.NewEncoder(w).Encode([]gitHubRelease{release})
				case "/repos/example/BBHyper/releases/assets/12":
					packageRequests.Add(1)
					if mode == "external redirect" {
						http.Redirect(w, r, "https://example.invalid/package?signature=never-log-this", http.StatusFound)
						return
					}
					if mode == "oversized stream" {
						w.(http.Flusher).Flush()
						_, _ = w.Write(files[12])
						_, _ = w.Write([]byte("X"))
						return
					}
					_, _ = w.Write(append([]byte("X"), files[12][1:]...))
				case "/repos/example/BBHyper/releases/assets/10":
					if mode == "untrusted manifest" {
						corrupt := append([]byte("X"), files[10][1:]...)
						_, _ = w.Write(corrupt)
						return
					}
					writeGitHubAsset(t, w, r, files)
				default:
					writeGitHubAsset(t, w, r, files)
				}
			}))
			cache := filepath.Join(t.TempDir(), "cache")
			result, err := client.Fetch(t.Context(), cache, Policy{InstalledVersion: "1.1.9"}, []ed25519.PublicKey{key}, "")
			if err == nil || result != nil || strings.Contains(err.Error(), "never-log-this") {
				t.Fatalf("untrusted response was accepted or leaked its redirect token: %+v, %v", result, err)
			}
			if mode == "untrusted manifest" && packageRequests.Load() != 0 {
				t.Fatal("a package was requested before manifest signature verification")
			}
			if mode == "external redirect" && !errors.Is(err, errGitHubRedirect) {
				t.Fatalf("unexpected redirect error: %v", err)
			}
			if mode == "oversized stream" && !strings.Contains(err.Error(), "exceeds the signed size") {
				t.Fatalf("unexpected oversized stream error: %v", err)
			}
			entries, err := os.ReadDir(cache)
			if (err != nil && !errors.Is(err, os.ErrNotExist)) || len(entries) != 0 {
				t.Fatalf("failed fetch left a cache entry: %v, %v", entries, err)
			}
		})
	}
}

func TestGitHubCanceledTransferLeavesNoPackage(t *testing.T) {
	release, key, files := gitHubReleaseFixture(t, "1.2.0", "stable", 10)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client := gitHubFixture(t, "", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/example/BBHyper/releases":
			_ = json.NewEncoder(w).Encode([]gitHubRelease{release})
		case "/repos/example/BBHyper/releases/assets/12":
			_, _ = w.Write(files[12][:1])
			w.(http.Flusher).Flush()
			cancel()
		default:
			writeGitHubAsset(t, w, r, files)
		}
	}))
	cache := filepath.Join(t.TempDir(), "cache")
	result, err := client.Fetch(ctx, cache, Policy{InstalledVersion: "1.1.9"}, []ed25519.PublicKey{key}, "")
	if !errors.Is(err, context.Canceled) || result != nil {
		t.Fatalf("canceled transfer returned %+v, %v", result, err)
	}
	entries, err := os.ReadDir(cache)
	if err != nil || len(entries) != 0 {
		t.Fatalf("canceled transfer left cache entries: %v, %v", entries, err)
	}
}

func TestGitHubRateLimitedDuringPublicPackageDownload(t *testing.T) {
	release, key, files := gitHubReleaseFixture(t, "1.2.0", "stable", 10)
	client := gitHubFixture(t, "", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/example/BBHyper/releases":
			_ = json.NewEncoder(w).Encode([]gitHubRelease{release})
		case "/repos/example/BBHyper/releases/assets/12":
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.WriteHeader(http.StatusForbidden)
		case "/example/BBHyper/releases/download/" + release.Tag + "/" + Package:
			_, _ = w.Write(files[12])
		default:
			writeGitHubAsset(t, w, r, files)
		}
	}))
	staged, err := client.Fetch(t.Context(), t.TempDir(), Policy{InstalledVersion: "1.1.9"}, []ed25519.PublicKey{key}, "")
	if err != nil || staged == nil || staged.Manifest.Version != "1.2.0" {
		t.Fatalf("public package download failed: %+v, %v", staged, err)
	}
}

func TestGitHubRateLimitedPublicRelease(t *testing.T) {
	for _, invalid := range []bool{false, true} {
		t.Run(fmt.Sprintf("invalid-signature-%t", invalid), func(t *testing.T) {
			release, key, files := gitHubReleaseFixture(t, "1.2.0-dev.10", "development", 10)
			var apiCalls, downloads atomic.Int32
			client := gitHubFixture(t, "", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "" {
					t.Fatal("sent a credential to a public release resource")
				}
				switch {
				case r.Host == "api.github.com":
					apiCalls.Add(1)
					w.Header().Set("X-RateLimit-Remaining", "0")
					w.WriteHeader(http.StatusForbidden)
				case strings.HasSuffix(r.URL.Path, "/releases.atom"):
					fmt.Fprint(w, `<feed xmlns="http://www.w3.org/2005/Atom">
						<entry><link rel="alternate" href="https://other.invalid/example/BBHyper/releases/tag/v9.0.0-dev.1" /></entry>
						<entry><link rel="alternate" href="https://github.com/example/BBHyper/releases/tag/v1.2.0-dev.10" />
							<content type="html">&lt;p&gt;Public release notes&lt;/p&gt;</content></entry>
					</feed>`)
				case r.URL.Path == "/example/BBHyper/releases/download/"+release.Tag+"/"+ManifestFile:
					_, _ = w.Write(files[10])
				case r.URL.Path == "/example/BBHyper/releases/download/"+release.Tag+"/"+SignatureFile:
					if invalid {
						_, _ = w.Write([]byte("invalid signature"))
					} else {
						_, _ = w.Write(files[11])
					}
				case r.URL.Path == "/example/BBHyper/releases/download/"+release.Tag+"/"+Package:
					downloads.Add(1)
					_, _ = w.Write(files[12])
				default:
					t.Errorf("unexpected GitHub request: %s %s", r.Host, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			policy := Policy{InstalledVersion: "1.2.0-dev.2", Channel: "development"}
			keys := []ed25519.PublicKey{key}
			result, err := client.Check(t.Context(), policy, keys)
			if invalid {
				if err == nil || result != nil || downloads.Load() != 0 {
					t.Fatalf("invalid signature was accepted: %+v, %v", result, err)
				}
				return
			}
			if err != nil || result == nil || result.Tag != release.Tag || result.Notes != "Public release notes" {
				t.Fatalf("unexpected public release: %+v, %v", result, err)
			}
			cache := t.TempDir()
			staged, err := client.Fetch(t.Context(), cache, policy, keys, result.ID)
			if err != nil || staged == nil || apiCalls.Load() != 1 || downloads.Load() != 1 {
				t.Fatalf("public package staging returned %+v, %v (API calls %d, downloads %d)", staged, err, apiCalls.Load(), downloads.Load())
			}
		})
	}
}

func TestGitHubRateLimitedPrivateRelease(t *testing.T) {
	var calls atomic.Int32
	client := gitHubFixture(t, "scoped-token", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Host != "api.github.com" || r.Header.Get("Authorization") != "Bearer scoped-token" {
			t.Error("private update check did not use only the authenticated API")
		}
		w.Header().Set("Retry-After", "90")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	for range 2 {
		result, err := client.Check(t.Context(), Policy{InstalledVersion: "1.0.0"}, []ed25519.PublicKey{make([]byte, ed25519.PublicKeySize)})
		if !errors.Is(err, ErrGitHubRateLimited) || result != nil {
			t.Fatalf("expected the rate limit error, got %+v and %v", result, err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("the rate-limited API was called %d times", calls.Load())
	}
}

func gitHubReleaseFixture(t *testing.T, version, channel string, base int64) (gitHubRelease, ed25519.PublicKey, map[int64][]byte) {
	t.Helper()
	root, key, _ := signedFixture(t, version, channel)
	release := gitHubRelease{Tag: "v" + version, Body: "Release " + version, Prerelease: channel != "stable"}
	files := make(map[int64][]byte)
	for index, name := range []string{ManifestFile, SignatureFile, Package} {
		data, err := root.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		id := base + int64(index)
		release.Assets = append(release.Assets, gitHubReleaseAsset{ID: id, Name: name, State: "uploaded", Size: int64(len(data))})
		files[id] = data
	}
	return release, key, files
}

func writeGitHubAsset(t *testing.T, w http.ResponseWriter, r *http.Request, sources ...map[int64][]byte) {
	t.Helper()
	path, asset := strings.CutPrefix(r.URL.Path, "/repos/example/BBHyper/releases/assets/")
	id, err := strconv.ParseInt(path, 10, 64)
	if !asset || err != nil || r.Header.Get("Accept") != gitHubAsset {
		t.Errorf("unexpected GitHub request: %s", r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	for _, source := range sources {
		if data, found := source[id]; found {
			_, _ = w.Write(data)
			return
		}
	}
	t.Errorf("unexpected asset ID: %d", id)
	w.WriteHeader(http.StatusNotFound)
}

type gitHubFixtureTransport struct {
	target    string
	transport http.RoundTripper
}

func (t gitHubFixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != "api.github.com" && req.URL.Host != "github.com" && req.URL.Host != "release-assets.githubusercontent.com" {
		return nil, fmt.Errorf("unapproved fixture host: %s", req.URL.Host)
	}
	copy := req.Clone(req.Context())
	copy.Host = req.URL.Host
	copy.URL.Host = t.target
	return t.transport.RoundTrip(copy)
}

func gitHubFixture(t *testing.T, token string, handler http.Handler) *GitHub {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client, err := NewGitHub("example/BBHyper", token)
	if err != nil {
		t.Fatal(err)
	}
	client.client.Transport = gitHubFixtureTransport{target: target.Host, transport: server.Client().Transport}
	return client
}
