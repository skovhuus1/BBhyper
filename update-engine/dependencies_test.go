package update

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestDependencyRepositoryPinsIndexAndArchives(t *testing.T) {
	open := func() *os.Root {
		t.Helper()
		root, err := os.OpenRoot(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { root.Close() })
		return root
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	source := open()
	must(source.Mkdir("pool", 0700))
	deb := []byte("package archive bytes")
	hash := sha256.Sum256(deb)
	sum := hex.EncodeToString(hash[:])
	name := "pool/" + sum + ".deb"
	must(source.WriteFile(name, deb, 0600))
	index := fmt.Sprintf("Package: hello\nVersion: 1.0\nArchitecture: amd64\nFilename: ./%s\nSize: %d\nSHA256: %s\n\n", name, len(deb), sum)
	must(source.WriteFile("Packages", []byte(strings.Replace(index, "./pool/", "https://example.test/", 1)), 0600))
	if _, err := CreateDependenciesManifest(source, []string{"hello"}); err == nil {
		t.Fatal("an external package filename was accepted")
	}
	must(source.WriteFile("Packages", []byte(index), 0600))
	manifest, err := CreateDependenciesManifest(source, []string{"hello"})
	must(err)
	payload, err := json.Marshal(manifest)
	must(err)
	public, private, err := ed25519.GenerateKey(rand.Reader)
	must(err)
	keys := []ed25519.PublicKey{public}
	digest := sha256.Sum256(payload)
	id := hex.EncodeToString(digest[:])
	must(source.WriteFile(DependenciesManifestFile, payload, 0600))
	must(source.WriteFile(DependenciesSignatureFile, []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(private, payload))), 0600))
	if _, _, err := VerifyDependencies(source, nil, id); err == nil {
		t.Fatal("verified without a trusted key")
	}
	if _, _, err := VerifyDependencies(source, keys, strings.Repeat("a", 64)); err == nil {
		t.Fatal("approved the wrong manifest ID")
	}
	verified, actual, err := VerifyDependencies(source, keys, id)
	must(err)
	if actual != id {
		t.Fatal("verified a different manifest")
	}
	must(SnapshotDependencies(t.Context(), source, open(), verified))
	delivery, err := OpenDependencyDelivery(source.Name(), id, keys)
	must(err)
	defer delivery.Close()
	var wire bytes.Buffer
	must(delivery.Send(t.Context(), &wire))
	if int64(wire.Len()) != delivery.Profile.Bytes {
		t.Fatal("wire length differs from the signed delivery")
	}
	corrupt := bytes.Clone(wire.Bytes())
	corrupt[len(corrupt)-1] ^= 1
	for label, frame := range map[string][]byte{
		"missing byte": wire.Bytes()[:wire.Len()-1],
		"extra byte":   append(bytes.Clone(wire.Bytes()), 0),
		"altered byte": corrupt,
	} {
		t.Run(label, func(t *testing.T) {
			cache := open()
			if _, err := ReceiveDependencies(t.Context(), bytes.NewReader(frame), cache, id, keys); err == nil {
				t.Fatal("invalid stream was accepted")
			}
			entries, err := os.ReadDir(cache.Name())
			must(err)
			if len(entries) != 0 {
				t.Fatal("invalid stream left a persistent cache entry")
			}
		})
	}
	if runtime.GOOS == "linux" {
		cache := open()
		staged, err := ReceiveDependencies(t.Context(), bytes.NewReader(wire.Bytes()), cache, id, keys)
		must(err)
		must(SnapshotDependencies(t.Context(), staged, open(), verified))
		must(staged.Close())
	}
	deb[0] ^= 1
	must(source.WriteFile(name, deb, 0600))
	if err := SnapshotDependencies(t.Context(), source, open(), verified); err == nil {
		t.Fatal("accepted an altered Debian archive")
	}
	if err := delivery.Send(t.Context(), io.Discard); err == nil {
		t.Fatal("sender accepted an altered Debian archive")
	}
}
