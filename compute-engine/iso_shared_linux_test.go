package compute

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSharedISOChecksBothHostsAndKeepsDestinationRevision(t *testing.T) {
	shared := NewID()
	source := ISOStore{ID: "provider", Name: "Provider archive", Directory: t.TempDir(), SharedID: shared}
	target := ISOStore{ID: "destination", Name: "Destination archive", Directory: t.TempDir(), SharedID: shared}
	const folder, name = "Operating systems", "Shared installer.iso"
	for _, store := range []ISOStore{source, target} {
		if err := os.Mkdir(filepath.Join(store.Directory, folder), 0755); err != nil {
			t.Fatal(err)
		}
	}
	path := folder + "/" + name
	sourcePath := filepath.Join(source.Directory, folder, name)
	targetPath := filepath.Join(target.Directory, folder, name)
	image := make([]byte, 17*2048)
	copy(image[16*2048+1:], "CD001")
	if err := os.WriteFile(sourcePath, image, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(sourcePath, targetPath); err != nil {
		t.Fatal(err)
	}
	listed, err := browseISOStores(t.Context(), []ISOStore{source}, ISOLibraryRequest{Store: source.ID, Folder: folder})
	if err != nil || len(listed.Entries) != 1 {
		t.Fatalf("source contents: %+v %v", listed, err)
	}
	reference := listed.Entries[0].ISO
	identify := ISOShareRequest{Source: reference}
	verified, err := verifySharedISO(t.Context(), []ISOStore{source}, identify)
	if err != nil || !verified.Valid(identify) || verified.Fingerprint.SHA256 != fmt.Sprintf("%x", sha256.Sum256(image)) {
		t.Fatalf("source fingerprint: %+v %v", verified, err)
	}
	match := ISOShareRequest{Match: verified.Fingerprint}
	result, err := verifySharedISO(t.Context(), []ISOStore{target}, match)
	if err != nil || !result.Valid(match) || result.File.Store != target.ID || result.File.Revision == reference.Revision {
		t.Fatalf("destination reference: %+v %v", result, err)
	}
	wrong := target
	wrong.SharedID = NewID()
	if _, err := verifySharedISO(t.Context(), []ISOStore{wrong}, match); !errors.Is(err, ErrISOShare) {
		t.Fatalf("unrelated store was accepted: %v", err)
	}
	if err := os.Remove(targetPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sourcePath, targetPath); err != nil {
		t.Fatal(err)
	}
	if _, err := verifySharedISO(t.Context(), []ISOStore{target}, match); !errors.Is(err, ErrISOFile) {
		t.Fatalf("symlink outside destination root was accepted: %v", err)
	}
	if err := os.Remove(targetPath); err != nil {
		t.Fatal(err)
	}
	changed := bytes.Clone(image)
	changed[1] = 'x'
	if err := os.WriteFile(targetPath, changed, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := verifySharedISO(t.Context(), []ISOStore{target}, match); !errors.Is(err, ErrISOContent) {
		t.Fatalf("different file with the same size was accepted: %v", err)
	}
	if _, err := resolveISOEntry(target, path, result.File.Revision); !errors.Is(err, ErrISORevision) {
		t.Fatalf("a replacement passed revision verification: %v", err)
	}
	original, err := os.ReadFile(sourcePath)
	if err != nil || !bytes.Equal(original, image) {
		t.Fatalf("source was changed: %d bytes %v", len(original), err)
	}
}

func TestSharedISOStoreConfigurationRejectsAmbiguousIdentity(t *testing.T) {
	identity := NewID()
	config := fmt.Sprintf(`[{"id":"nfs","name":"Shared storage","directory":"/mnt/nfs","sharedId":%q}]`, identity)
	stores, err := readISOStores(strings.NewReader(config))
	if err != nil || len(stores) != 2 || stores[0].SharedID != "" || stores[1].SharedID != identity {
		t.Fatalf("shared storage configuration: %+v %v", stores, err)
	}
	second := fmt.Sprintf(`,{"id":"smb","name":"Another storage","directory":"/mnt/smb","sharedId":%q}]`, identity)
	if _, err := readISOStores(strings.NewReader(strings.TrimSuffix(config, "]") + second)); !errors.Is(err, ErrISOStore) {
		t.Fatalf("duplicate shared ID accepted: %v", err)
	}
}
