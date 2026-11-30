package update

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSignedReleaseDetectsTampering(t *testing.T) {
	dir := t.TempDir()
	for _, name := range assets {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("fixture-"+name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	m, err := CreateManifest(root, "1.0.0-beta.3", "beta", strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(private)
	signature := ed25519.Sign(private, body)
	verified, err := VerifyManifest(body, signature, public)
	if err != nil {
		t.Fatal(err)
	}
	if err := verified.VerifyArtifacts(root); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyManifest(append(body, '\n'), signature, public); err == nil {
		t.Fatal("changed manifest was accepted")
	}
	for _, name := range []string{Image, SBOM} {
		if err := root.Remove(name); err != nil {
			t.Fatal(err)
		}
	}
	if err := verified.VerifyArtifact(root, Package); err != nil {
		t.Fatalf("standalone update package was rejected: %v", err)
	}
	if err := verified.VerifyArtifacts(root); err == nil {
		t.Fatal("whole-release verification accepted missing artifacts")
	}
	if err := verified.VerifyArtifact(root, "../"+Package); err == nil {
		t.Fatal("unlisted path was accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, Package), []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verified.VerifyArtifact(root, Package); err == nil {
		t.Fatal("changed update package was accepted")
	}
}

func TestInvalidReleaseMetadata(t *testing.T) {
	m := Manifest{Schema: 1, Product: "BBHyper", Version: "1.0.0-beta.03", Channel: "beta", Architecture: "amd64", Debian: "trixie", Commit: strings.Repeat("a", 40)}
	if err := m.validateMetadata(); err == nil {
		t.Fatal("invalid SemVer was accepted")
	}
	m.Version = "1.0.0"
	if err := m.validateMetadata(); err == nil {
		t.Fatal("stable version was accepted on beta channel")
	}
}
