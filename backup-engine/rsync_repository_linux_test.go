package backup

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"filippo.io/age"
)

func TestNativeRsyncRepository(t *testing.T) {
	portValue := os.Getenv("BBHYPER_TEST_RSYNC_PORT")
	if portValue == "" {
		t.Skip("requires a disposable OpenSSH server with stock rsync")
	}
	port, err := strconv.ParseUint(portValue, 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	privateKey, err := os.ReadFile(os.Getenv("BBHYPER_TEST_RSYNC_KEY"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	const repositoryID = "579e64c6-40b1-443c-82e7-942df1530103"
	serverDir := os.Getenv("BBHYPER_TEST_RSYNC_DIRECTORY")
	input := RsyncConnectionRequest{RepositoryID: repositoryID, Host: "127.0.0.1", Port: uint16(port),
		User: "fixture-backup", RemotePath: serverDir, HostFingerprint: os.Getenv("BBHYPER_TEST_RSYNC_FINGERPRINT"),
		Password: os.Getenv("BBHYPER_TEST_RSYNC_PASSWORD"), BandwidthKiBps: 4096}
	bad := input
	bad.HostFingerprint = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	if check, err := TestRsyncConnection(ctx, bad); check.Ready || !errors.Is(err, ErrRsyncHostKey) {
		t.Fatalf("untrusted SSH server passed: %+v, %v", check, err)
	}
	bad = input
	bad.Password = "incorrect-fixture-password"
	if check, err := TestRsyncConnection(ctx, bad); check.Ready || !errors.Is(err, ErrRsyncRepository) {
		t.Fatalf("incorrect SSH password passed: %+v, %v", check, err)
	}
	if check, err := TestRsyncConnection(ctx, input); err != nil || !check.Ready || !check.ProbeCleaned || check.AvailableBytes == nil {
		t.Fatalf("Rsync preflight failed: %+v, %v", check, err)
	}
	input.Password, input.PrivateKey = "", string(privateKey)
	entries, err := os.ReadDir(serverDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("Rsync preflight left files on the server: %v, %v", entries, err)
	}
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	registry := filepath.Join(work, "registry")
	registration := RsyncRegistrationRequest{RsyncConnectionRequest: input, Name: "Native Rsync fixture", RecoveryIdentity: identity.String()}
	for range 2 {
		if result, err := registerRsyncRepository(ctx, registry, registration); err != nil || !result.Ready || !result.ProbeCleaned {
			t.Fatalf("Rsync registration failed: %+v, %v", result, err)
		}
	}
	for _, name := range []string{repositoryID + rsyncProfileSuffix, "." + repositoryID + ".rsync-ssh", "." + repositoryID + ".rsync-age"} {
		testFile, err := os.Stat(filepath.Join(registry, name))
		if err != nil || testFile.Mode().Perm() != 0600 {
			t.Fatalf("private Rsync configuration required: %s (%v)", name, err)
		}
	}
	other := input
	other.RepositoryID = "707f7f6a-9474-40a2-8376-142079cbe84f"
	if check, err := TestRsyncConnection(ctx, other); check.Ready || !errors.Is(err, ErrIntegrity) {
		t.Fatalf("another repository ID was accepted: %+v, %v", check, err)
	}
	catalog, err := readManagedCatalog(ctx, registry, CatalogQuery{})
	if err != nil || !catalog.Valid(CatalogQuery{}) || len(catalog.Repositories) != 1 || catalog.Repositories[0].Kind != "rsync" {
		t.Fatalf("Rsync repository missing from catalog: %+v, %v", catalog, err)
	}
	source := ManagedRepository{ID: "9eb91ec6-dafd-43c9-84aa-1b9648f700e0", Path: filepath.Join(work, "source"), Name: "Source"}
	destination := ManagedRepository{ID: "41694531-c396-43d9-be22-da88fd31bc33", Path: filepath.Join(work, "restored"), Name: "Restored"}
	for _, item := range []ManagedRepository{source, destination} {
		if err := os.Mkdir(item.Path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := Initialize(item.Path); err != nil {
			t.Fatal(err)
		}
		if err := registerManagedRepository(registry, item); err != nil {
			t.Fatal(err)
		}
	}
	local, err := source.open()
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	disk := make([]byte, 256<<10)
	copy(disk, "encrypted Rsync transfer must preserve this fixture content")
	point := publishChunkTestPoint(t, local, chunkTestFull, bytes.NewReader(disk), uint64(len(disk)), nil, nil)
	keys := VerificationRequest{RepositoryID: source.ID, PointID: point.Manifest.ID, ManifestSHA256: point.SHA256}
	copyRequest := CopyRequest{VerificationRequest: keys, DestinationRepositoryID: repositoryID}
	for _, reused := range []bool{false, true} {
		if result, err := copyManagedPoint(ctx, registry, copyRequest); err != nil || result.Reused != reused {
			t.Fatalf("Rsync copy returned %+v, %v (expected reuse: %t)", result, err, reused)
		}
	}
	objectPath := filepath.Join(serverDir, offsiteObjectName(point.Manifest.ID))
	remoteObject, err := os.ReadFile(objectPath)
	if err != nil || !bytes.HasPrefix(remoteObject, []byte("age-encryption.org/v1")) || bytes.Contains(remoteObject, disk[:40]) {
		t.Fatalf("Rsync did not store only the encrypted archive: %v", err)
	}
	keys.RepositoryID, keys.Offsite = repositoryID, true
	if result, err := verifyManagedPoint(ctx, registry, keys); err != nil || result.ManifestSHA256 != point.SHA256 {
		t.Fatalf("Rsync verification failed: %+v, %v", result, err)
	}
	keys.Offsite = false
	if _, err := copyManagedPoint(ctx, registry, CopyRequest{VerificationRequest: keys, DestinationRepositoryID: destination.ID}); err != nil {
		t.Fatalf("Rsync recovery to local storage failed: %v", err)
	}
	restored, err := destination.open()
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	published, err := restored.OpenPoint(point.Manifest.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer published.Close()
	if err := published.Verify(ctx); err != nil || published.SHA256 != point.SHA256 {
		t.Fatalf("restored Rsync point changed: %v", err)
	}
	remoteObject[len(remoteObject)-7] ^= 0xff
	if err := os.WriteFile(objectPath, remoteObject, 0600); err != nil {
		t.Fatal(err)
	}
	keys.Offsite = true
	if _, err := verifyManagedPoint(ctx, registry, keys); err == nil {
		t.Fatal("Rsync verification accepted a modified archive")
	}
}
