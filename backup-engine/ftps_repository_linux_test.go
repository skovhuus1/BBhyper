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

func TestFTPSRejectsPlainFTPAndCommandSeparators(t *testing.T) {
	request := FTPSConnectionRequest{RepositoryID: "579e64c6-40b1-443c-82e7-942df1530103",
		FTPSLocation: FTPSLocation{Mode: "explicit", Host: "ftp.example.test", Port: 21, Directory: "/backup data"},
		Username:     "backup", Password: "password/with spaces"}
	if !request.Valid() {
		t.Fatal("safe explicit FTPS configuration refused")
	}
	for _, invalid := range []FTPSLocation{
		{Mode: "ftp", Host: "ftp.example.test", Port: 21, Directory: "/root"},
		{Mode: "explicit", Host: "ftp.example.test", Port: 21, Directory: "/nested/../root"},
		{Mode: "implicit", Host: "ftp.example.test", Port: 990, Directory: "/root\r\nDELE other"},
	} {
		bad := request
		bad.FTPSLocation = invalid
		if bad.Valid() {
			t.Fatalf("unsafe FTPS configuration accepted: %+v", invalid)
		}
	}
	request.Password = "password\nwrong"
	if request.Valid() {
		t.Fatal("FTP command separator was accepted as part of a password")
	}
}

func TestNativeFTPSRepository(t *testing.T) {
	portValue := os.Getenv("BBHYPER_TEST_FTPS_PORT")
	if portValue == "" {
		t.Skip("requires a disposable ProFTPD server")
	}
	port, err := strconv.ParseUint(portValue, 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	pem, err := os.ReadFile(os.Getenv("BBHYPER_TEST_FTPS_CA"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	const repositoryID = "579e64c6-40b1-443c-82e7-942df1530103"
	input := FTPSConnectionRequest{RepositoryID: repositoryID, Username: "fixture-backup", Password: os.Getenv("BBHYPER_TEST_FTPS_PASSWORD"),
		FTPSLocation:         FTPSLocation{Host: "127.0.0.1", Port: uint16(port), Directory: "/backup data", Mode: os.Getenv("BBHYPER_TEST_FTPS_MODE")},
		CertificateAuthority: string(pem)}
	for _, request := range []FTPSConnectionRequest{
		{RepositoryID: repositoryID, FTPSLocation: input.FTPSLocation, Username: input.Username, Password: input.Password},
		{RepositoryID: repositoryID, FTPSLocation: input.FTPSLocation, Username: input.Username, Password: "incorrect-fixture-password", CertificateAuthority: input.CertificateAuthority},
	} {
		if check, err := TestFTPSConnection(ctx, request); check.Ready || !errors.Is(err, ErrFTPSRepository) {
			t.Fatalf("an untrusted certificate or wrong password passed: %+v, %v", check, err)
		}
	}
	serverDir := os.Getenv("BBHYPER_TEST_FTPS_DIRECTORY")
	check, err := TestFTPSConnection(ctx, input)
	if os.Getenv("BBHYPER_TEST_FTPS_OVERWRITE") == "on" {
		if check.Ready || !errors.Is(err, ErrFTPSPublication) {
			t.Fatalf("FTPS server overwrites files but passed setup: %+v, %v", check, err)
		}
		entries, err := os.ReadDir(serverDir)
		if err != nil || len(entries) != 0 {
			t.Fatalf("failed capability test left temporary files: %v, %v", entries, err)
		}
		return
	}
	if err != nil || !check.Ready || !check.ProbeCleaned {
		t.Fatalf("FTPS preflight failed: %+v, %v", check, err)
	}
	entries, err := os.ReadDir(serverDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("successful capability test left temporary files: %v, %v", entries, err)
	}
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	registry := filepath.Join(work, "registry")
	registration := FTPSRegistrationRequest{FTPSConnectionRequest: input, Name: "Native FTPS fixture", RecoveryIdentity: identity.String()}
	for range 2 {
		if result, err := registerFTPSRepository(ctx, registry, registration); err != nil || !result.Ready || !result.ProbeCleaned {
			t.Fatalf("FTPS registration failed: %+v, %v", result, err)
		}
	}
	for _, name := range []string{repositoryID + ftpsProfileSuffix, "." + repositoryID + ".ftps-auth", "." + repositoryID + ".ftps-age", "." + repositoryID + ".ftps-ca"} {
		testFile, err := os.Stat(filepath.Join(registry, name))
		if err != nil || testFile.Mode().Perm() != 0600 {
			t.Fatalf("private FTPS configuration required: %s (%v)", name, err)
		}
	}
	other := input
	other.RepositoryID = "707f7f6a-9474-40a2-8376-142079cbe84f"
	if check, err := TestFTPSConnection(ctx, other); check.Ready || !errors.Is(err, ErrIntegrity) {
		t.Fatalf("another repository ID was accepted: %+v, %v", check, err)
	}
	catalog, err := readManagedCatalog(ctx, registry, CatalogQuery{})
	if err != nil || !catalog.Valid(CatalogQuery{}) || len(catalog.Repositories) != 1 || catalog.Repositories[0].Kind != "ftps" {
		t.Fatalf("FTPS repository missing from catalog: %+v, %v", catalog, err)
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
	copy(disk, "encrypted FTPS transfer must preserve this fixture content")
	point := publishChunkTestPoint(t, local, chunkTestFull, bytes.NewReader(disk), uint64(len(disk)), nil, nil)
	keys := VerificationRequest{RepositoryID: source.ID, PointID: point.Manifest.ID, ManifestSHA256: point.SHA256}
	copyRequest := CopyRequest{VerificationRequest: keys, DestinationRepositoryID: repositoryID}
	for _, reused := range []bool{false, true} {
		if result, err := copyManagedPoint(ctx, registry, copyRequest); err != nil || result.Reused != reused {
			t.Fatalf("FTPS copy returned %+v, %v (expected reuse: %t)", result, err, reused)
		}
	}
	objectPath := filepath.Join(serverDir, offsiteObjectName(point.Manifest.ID))
	remoteObject, err := os.ReadFile(objectPath)
	if err != nil || !bytes.HasPrefix(remoteObject, []byte("age-encryption.org/v1")) || bytes.Contains(remoteObject, disk[:40]) {
		t.Fatalf("FTPS did not store only the encrypted archive: %v", err)
	}
	keys.RepositoryID, keys.Offsite = repositoryID, true
	if result, err := verifyManagedPoint(ctx, registry, keys); err != nil || result.ManifestSHA256 != point.SHA256 {
		t.Fatalf("FTPS verification failed: %+v, %v", result, err)
	}
	keys.Offsite = false
	if _, err := copyManagedPoint(ctx, registry, CopyRequest{VerificationRequest: keys, DestinationRepositoryID: destination.ID}); err != nil {
		t.Fatalf("FTPS recovery to local storage failed: %v", err)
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
		t.Fatalf("restored FTPS point changed: %v", err)
	}
	remoteObject[len(remoteObject)-7] ^= 0xff
	if err := os.WriteFile(objectPath, remoteObject, 0600); err != nil {
		t.Fatal(err)
	}
	keys.Offsite = true
	if _, err := verifyManagedPoint(ctx, registry, keys); err == nil {
		t.Fatal("FTPS verification accepted a modified archive")
	}
}
