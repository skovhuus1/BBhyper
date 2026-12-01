package update

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestStageSignedUpdate(t *testing.T) {
	source, key, manifest := signedFixture(t, "1.0.0-beta.10", "beta")
	cache := filepath.Join(t.TempDir(), "cache")
	policy := Policy{InstalledVersion: "1.0.0-beta.9", Channel: "beta"}
	oldKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keys := []ed25519.PublicKey{oldKey, key}

	var results [2]StagedUpdate
	var errs [2]error
	var workers sync.WaitGroup
	for i := range results {
		workers.Go(func() {
			results[i], errs[i] = Stage(t.Context(), source, cache, policy, keys)
		})
	}
	workers.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if results[0].ID != results[1].ID || results[0].Reused == results[1].Reused {
		t.Fatalf("concurrent imports did not publish and reuse one update: %+v", results)
	}
	id := results[0].ID
	if results[0].Manifest.Version != manifest.Version || !digest.MatchString(id) {
		t.Fatalf("invalid staged release: %+v", results[0])
	}
	entries, err := os.ReadDir(cache)
	if err != nil || len(entries) != 1 || entries[0].Name() != id {
		t.Fatalf("unexpected cache entries: %v, %v", entries, err)
	}
	if err := os.WriteFile(filepath.Join(cache, id, Package), []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Stage(t.Context(), source, cache, policy, keys); err == nil {
		t.Fatal("corrupt cached update was reused")
	}
}

func TestStageRejectsUntrustedOrIneligibleRelease(t *testing.T) {
	source, key, _ := signedFixture(t, "1.2.0", "stable")
	otherKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		policy Policy
		key    ed25519.PublicKey
		want   string
	}{
		{"untrusted key", Policy{InstalledVersion: "1.1.0"}, otherKey, "trusted key"},
		{"older version", Policy{InstalledVersion: "1.9.0"}, key, "newer"},
		{"same version with build metadata", Policy{InstalledVersion: "1.2.0+build.42"}, key, "newer"},
		{"different channel", Policy{InstalledVersion: "1.1.0", Channel: "beta"}, key, "channel"},
		{"invalid installed version", Policy{InstalledVersion: "1.01.0"}, key, "installed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cache := filepath.Join(t.TempDir(), "cache")
			_, err := Stage(t.Context(), source, cache, test.policy, []ed25519.PublicKey{test.key})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("want %q error, got %v", test.want, err)
			}
			if _, err := os.Stat(cache); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("ineligible release created a cache: %v", err)
			}
		})
	}
}

func TestStageValidatesCopiedPackageAndCleansUp(t *testing.T) {
	source, key, _ := signedFixture(t, "1.2.0", "stable")
	cache := filepath.Join(t.TempDir(), "cache")
	policy := Policy{InstalledVersion: "1.1.0"}
	keys := []ed25519.PublicKey{key}
	packageData := []byte("fixture-" + Package)
	corrupt := append([]byte(nil), packageData...)
	corrupt[0] = 'X'
	if err := source.WriteFile(Package, corrupt, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Stage(t.Context(), source, cache, policy, keys); err == nil || !strings.Contains(err.Error(), "differs") {
		t.Fatalf("tampered package was not rejected by checksum: %v", err)
	}
	if entries, err := os.ReadDir(cache); err != nil || len(entries) != 0 {
		t.Fatalf("failed import left cache entries: %v, %v", entries, err)
	}
	if err := source.WriteFile(Package, packageData, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Stage(ctx, source, cache, policy, keys); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled import returned %v", err)
	}
	if result, err := Stage(t.Context(), source, cache, policy, keys); err != nil || result.Reused {
		t.Fatalf("retry after failed import was not published: %+v, %v", result, err)
	}
}

func signedFixture(t *testing.T, version, channel string) (*os.Root, ed25519.PublicKey, Manifest) {
	t.Helper()
	return signedFixtureWithPackage(t, version, channel, []byte("fixture-"+Package))
}

func signedFixtureWithPackage(t *testing.T, version, channel string, archive []byte) (*os.Root, ed25519.PublicKey, Manifest) {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	for _, name := range assets {
		data := []byte("fixture-" + name)
		if name == Package {
			data = archive
		}
		if err := root.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	manifest, err := CreateManifest(root, version, channel, strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(private)
	signature := base64.StdEncoding.EncodeToString(ed25519.Sign(private, payload))
	if err := root.WriteFile(ManifestFile, payload, 0600); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile(SignatureFile, []byte(signature+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{Image, SBOM} {
		if err := root.Remove(name); err != nil {
			t.Fatal(err)
		}
	}
	return root, public, manifest
}
