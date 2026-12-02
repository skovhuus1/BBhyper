package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeManagedBackupCopy(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_MANAGED_BACKUP") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable Linux filesystem")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	work := t.TempDir()
	registry := filepath.Join(work, "registry")
	sourceID, destinationID, rejectedID := "a1b190be-ae78-4ce8-84cf-cd1f6a2293bd", "b6dbd76b-3b08-4ce0-89ad-a69a79de0c30", "e5fe414c-3678-4c12-8f81-8bdf52798406"
	for _, id := range []string{sourceID, destinationID, rejectedID} {
		path := filepath.Join(work, id)
		must(os.Mkdir(path, 0700))
		must(Initialize(path))
		must(registerManagedRepository(registry, ManagedRepository{ID: id, Path: path, Name: "Repository " + id}))
	}
	source, err := OpenRepository(filepath.Join(work, sourceID))
	must(err)
	defer source.Close()
	destination, err := OpenRepository(filepath.Join(work, destinationID))
	must(err)
	defer destination.Close()
	pointID := "0ed8b2df-6e91-4217-b9ca-a9d782a19c41"
	stage, err := source.Begin(pointID)
	must(err)
	defer stage.Close()
	must(stage.Root().Mkdir(TPMDirectory, 0700))
	var manifestFiles []File
	for _, name := range []string{DiskName, EFIName, TPMDirectory + "/state"} {
		must(stage.Root().WriteFile(name, []byte(name), 0600))
		entry, err := stage.Fingerprint(t.Context(), name)
		must(err)
		manifestFiles = append(manifestFiles, entry)
	}
	_, err = stage.Seal(Manifest{Version: Version, ID: pointID, VMID: destinationID, CreatedAt: time.Now().UTC(),
		Definition: []byte(`{"name":"Copy fixture"}`), VirtualBytes: 512, Files: manifestFiles})
	must(err)
	must(stage.Publish())
	// Valid older writers may use different manifest whitespace.
	origin := filepath.Join(work, sourceID, pointID)
	raw, err := os.ReadFile(filepath.Join(origin, manifestName))
	must(err)
	raw = append(raw, '\n')
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	must(os.WriteFile(filepath.Join(origin, manifestName), raw, 0600))
	must(os.WriteFile(filepath.Join(origin, sealName), []byte(digest), 0600))
	input := CopyRequest{VerificationRequest: VerificationRequest{RepositoryID: sourceID, PointID: pointID, ManifestSHA256: digest},
		DestinationRepositoryID: destinationID}
	receipt, err := copyManagedPoint(t.Context(), registry, input)
	must(err)
	if !(CopyStatus{State: "completed", Receipt: &receipt}).Valid(input) || receipt.Reused || receipt.Files != 3 {
		t.Fatalf("unexpected copy receipt: %+v", receipt)
	}
	point, err := destination.OpenPoint(pointID)
	must(err)
	defer point.Close()
	must(point.Verify(t.Context()))
	if !bytes.Equal(point.rawManifest, raw) {
		t.Fatal("the target rewrote the sealed source manifest")
	}
	different := input
	different.ManifestSHA256 = fmt.Sprintf("%064x", 1)
	if _, err := copyManagedPoint(t.Context(), registry, different); !errors.Is(err, os.ErrExist) {
		t.Fatalf("destination identifier conflict: %v", err)
	}
	again, err := copyManagedPoint(t.Context(), registry, input)
	must(err)
	if !again.Reused {
		t.Fatal("replay did not verify and reuse the copy")
	}
	rejected := input
	rejected.DestinationRepositoryID = rejectedID
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := copyManagedPoint(ctx, registry, rejected); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled copy should stop: %v", err)
	}
	must(os.WriteFile(filepath.Join(origin, DiskName), bytes.Repeat([]byte{0}, len(DiskName)), 0600))
	if _, err := copyManagedPoint(t.Context(), registry, rejected); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("source corruption was not caught before publication: %v", err)
	}
	for _, name := range []string{pointID, ".partial-" + pointID} {
		if _, err := os.Stat(filepath.Join(work, rejectedID, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a failed copy left %s: %v", name, err)
		}
	}
	must(point.Verify(t.Context()))
}
