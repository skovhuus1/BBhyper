package backup

import (
	"bytes"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"filippo.io/age"
	"golang.org/x/net/webdav"
)

func TestWebDAVEndpointAndCredentials(t *testing.T) {
	const repositoryID = "579e64c6-40b1-443c-82e7-942df1530103"
	request := WebDAVConnectionRequest{RepositoryID: repositoryID, Endpoint: "https://backup.example.net/dav/Shared%20data",
		WebDAVCredentials: WebDAVCredentials{Username: "fixture", Password: "fixture=with,comma"}}
	if !request.Valid() || parseWebDAVEndpoint(request.Endpoint).String() != "https://backup.example.net/dav/Shared%20data/" {
		t.Fatal("an escaped WebDAV folder was refused")
	}
	for _, value := range []string{"http://backup.example.net/", "https://user@backup.example.net/", "https://backup.example.net/a%2fb",
		"https://backup.example.net/a/../b", "https://backup.example.net/#", "https://backup.example.net/dav?raw=1"} {
		if parseWebDAVEndpoint(value) != nil {
			t.Errorf("invalid WebDAV endpoint accepted: %s", value)
		}
	}
	if (WebDAVCredentials{Username: "fixture", Token: "fixture.token"}).valid() || (WebDAVCredentials{Token: "fixture\r\nheader"}).valid() {
		t.Fatal("conflicting or malformed WebDAV credentials accepted")
	}
}

func TestNativeWebDAVRepository(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root-owned local backup repositories and credential files")
	}
	ctx := t.Context()
	work := t.TempDir()
	serverDir := filepath.Join(work, "remote")
	if err := os.Mkdir(serverDir, 0700); err != nil {
		t.Fatal(err)
	}
	const repositoryID = "579e64c6-40b1-443c-82e7-942df1530103"
	const password = "fixture=with,comma"
	const token = "fixture.test-token"
	filesystem := &webdav.Handler{Prefix: "/dav/backup data", FileSystem: webdav.Dir(serverDir), LockSystem: webdav.NewMemLS()}
	var ignoreOverwrite atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, basic := r.BasicAuth()
		if !(basic && user == "fixture" && pass == password) && r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if ignoreOverwrite.Load() && r.Method == "MOVE" {
			r.Header.Set("Overwrite", "T")
		}
		filesystem.ServeHTTP(w, r)
	}))
	defer server.Close()
	pemCA := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	input := WebDAVConnectionRequest{RepositoryID: repositoryID, Endpoint: server.URL + "/dav/backup%20data/", CertificateAuthority: string(pemCA),
		WebDAVCredentials: WebDAVCredentials{Username: "fixture", Password: password}}
	wrong := input
	wrong.Password += "-incorrect"
	if check, err := TestWebDAVConnection(ctx, wrong); check.Ready || !errors.Is(err, ErrWebDAVRepository) {
		t.Fatalf("bad WebDAV credentials passed: %+v, %v", check, err)
	}
	check, err := TestWebDAVConnection(ctx, input)
	if err != nil || !check.Ready || !check.ProbeCleaned {
		t.Fatalf("WebDAV preflight failed: %+v, %v", check, err)
	}
	otherAuth := input
	otherAuth.WebDAVCredentials = WebDAVCredentials{Token: token}
	if check, err := TestWebDAVConnection(ctx, otherAuth); err != nil || !check.Ready {
		t.Fatalf("WebDAV bearer token was not accepted: %+v, %v", check, err)
	}
	ignoreOverwrite.Store(true)
	if check, err := TestWebDAVConnection(ctx, input); check.Ready || !errors.Is(err, ErrWebDAVPublication) {
		t.Fatalf("a server that overwrites existing objects passed setup: %+v, %v", check, err)
	}
	ignoreOverwrite.Store(false)
	if files, err := os.ReadDir(serverDir); err != nil || len(files) != 0 {
		t.Fatalf("WebDAV preflight left files on the server: %v, %v", files, err)
	}

	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	registry := filepath.Join(work, "registry")
	registration := WebDAVRegistrationRequest{WebDAVConnectionRequest: input, Name: "WebDAV fixture", RecoveryIdentity: identity.String()}
	for range 2 {
		result, err := registerWebDAVRepository(ctx, registry, registration)
		if err != nil || !result.Ready {
			t.Fatalf("WebDAV registration returned %+v, %v", result, err)
		}
	}
	for _, name := range []string{repositoryID + ".webdav.json", "." + repositoryID + ".webdav-auth", "." + repositoryID + ".webdav-age", "." + repositoryID + ".webdav-ca"} {
		mode, err := os.Stat(filepath.Join(registry, name))
		if err != nil || mode.Mode().Perm() != 0600 {
			t.Fatalf("WebDAV registration file is not private: %s (%v)", name, err)
		}
	}
	other := input
	other.RepositoryID = "707f7f6a-9474-40a2-8376-142079cbe84f"
	if check, err := TestWebDAVConnection(ctx, other); check.Ready || !errors.Is(err, ErrIntegrity) {
		t.Fatalf("another repository ID was accepted: %+v, %v", check, err)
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
	copy(disk, "fixture disk that must survive encrypted WebDAV transfer")
	point := publishChunkTestPoint(t, local, chunkTestFull, bytes.NewReader(disk), uint64(len(disk)), nil, nil)
	keys := VerificationRequest{RepositoryID: source.ID, PointID: point.Manifest.ID, ManifestSHA256: point.SHA256}
	copyRequest := CopyRequest{VerificationRequest: keys, DestinationRepositoryID: repositoryID}
	if result, err := copyManagedPoint(ctx, registry, copyRequest); err != nil || result.Reused || !result.ProtectedUntil.IsZero() {
		t.Fatalf("WebDAV copy failed: %+v, %v", result, err)
	}
	if result, err := copyManagedPoint(ctx, registry, copyRequest); err != nil || !result.Reused {
		t.Fatalf("WebDAV retry did not reuse the copied archive: %+v, %v", result, err)
	}
	remoteObject, err := os.ReadFile(filepath.Join(serverDir, offsiteObjectName(point.Manifest.ID)))
	if err != nil || !bytes.HasPrefix(remoteObject, []byte("age-encryption.org/v1")) || bytes.Contains(remoteObject, disk[:40]) {
		t.Fatalf("WebDAV did not store only the encrypted archive: %v", err)
	}
	keys.RepositoryID, keys.Offsite = repositoryID, true
	if result, err := verifyManagedPoint(ctx, registry, keys); err != nil || result.ManifestSHA256 != point.SHA256 || !result.ProtectedUntil.IsZero() {
		t.Fatalf("WebDAV verification failed: %+v, %v", result, err)
	}
	keys.Offsite = false
	if _, err := copyManagedPoint(ctx, registry, CopyRequest{VerificationRequest: keys, DestinationRepositoryID: destination.ID}); err != nil {
		t.Fatalf("WebDAV recovery to local storage failed: %v", err)
	}
	restored, err := destination.open()
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	read, err := restored.OpenPoint(point.Manifest.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	if err := read.Verify(ctx); err != nil || read.SHA256 != point.SHA256 {
		t.Fatalf("the restored WebDAV point changed: %v", err)
	}
}
