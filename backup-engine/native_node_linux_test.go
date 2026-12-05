package backup

import (
	"bytes"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
)

const (
	nativeTestExport = "809102d8-a8d2-406a-956a-50b897c97439"
	nativeTestOther  = "f1b14720-734c-416b-9466-4539803df7bc"
)

func TestBBHyperBackupNodeCopyAndRecovery(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root-owned backup data and credential files")
	}
	ctx := t.Context()
	stateDir := nativeTestPrivateDir(t)
	role := func(action, id, name string) NativeBackupNodeState {
		t.Helper()
		result, err := configureNativeBackupNode(stateDir, NativeBackupNodeCommand{Action: action, ID: id, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if state := role("status", "", ""); state.Enabled || len(state.Exports) != 0 {
		t.Fatalf("unexpected default state: %+v", state)
	}
	role("enable", "", "")
	created := role("create-export", nativeTestExport, "Remote BBHyper")
	other := role("create-export", nativeTestOther, "Other source")
	token := created.Token
	if token == "" || created.TokenExportID != nativeTestExport || token == other.Token ||
		role("create-export", nativeTestExport, "Remote BBHyper").Token != "" || role("status", "", "").Token != "" {
		t.Fatal("duplicate or leaked export credentials")
	}
	raw, err := os.ReadFile(filepath.Join(stateDir, nativeBackupConfig))
	if err != nil || bytes.Contains(raw, []byte(token)) || bytes.Contains(raw, []byte(other.Token)) {
		t.Fatal("plaintext export credential persisted on receiver")
	}

	root, err := openDirectory(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	receiver := nativeBackupReceiver{directory: root}
	server := httptest.NewUnstartedServer(receiver)
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	input := WebDAVConnectionRequest{RepositoryID: nativeTestExport, Endpoint: server.URL + nativeBackupPath + nativeTestExport + "/",
		CertificateAuthority: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})),
		Native:               true, WebDAVCredentials: WebDAVCredentials{Token: token}}
	wrong := input
	wrong.Token = other.Token
	if check, err := TestWebDAVConnection(ctx, wrong); check.Ready || !errors.Is(err, ErrWebDAVRepository) {
		t.Fatalf("other export token passed: %+v, %v", check, err)
	}
	wrong = input
	wrong.Endpoint = server.URL + nativeBackupPath + nativeTestOther + "/"
	if wrong.Valid() {
		t.Fatal("address and export ID can disagree")
	}
	wrong = input
	wrong.CertificateAuthority = ""
	if wrong.Valid() {
		t.Fatal("native export allowed unpinned TLS")
	}
	registration := WebDAVRegistrationRequest{WebDAVConnectionRequest: input, Name: "Remote BBHyper", RecoveryIdentity: identity.String()}
	sourceConfig, recoveryConfig := nativeTestPrivateDir(t), nativeTestPrivateDir(t)
	register := func(config string, request WebDAVRegistrationRequest) {
		t.Helper()
		result, err := registerWebDAVRepository(ctx, config, request)
		if err != nil || !result.Ready || !result.ProbeCleaned || result.AvailableBytes == nil {
			t.Fatalf("native registration returned %+v, %v", result, err)
		}
	}
	register(sourceConfig, registration)
	sourceRegistry, err := openDirectory(sourceConfig)
	if err != nil {
		t.Fatal(err)
	}
	items, err := listManagedRepositories(ctx, sourceRegistry)
	sourceRegistry.Close()
	if err != nil || len(items) != 1 || items[0].Kind != "bbhyper" {
		t.Fatalf("native catalog returned %+v, %v", items, err)
	}
	source := nativeTestLocalRepository(t, sourceConfig, "6000198b-5239-4bf3-a33b-1eda66fad783")
	disk := make([]byte, 256<<10)
	copy(disk, "fixture disk that must survive encrypted BBHyper backup node transfer")
	point := publishChunkTestPoint(t, source, chunkTestFull, bytes.NewReader(disk), uint64(len(disk)), nil, nil)
	source.Close()
	keys := VerificationRequest{RepositoryID: "6000198b-5239-4bf3-a33b-1eda66fad783", PointID: point.Manifest.ID, ManifestSHA256: point.SHA256}
	copyInput := CopyRequest{VerificationRequest: keys, DestinationRepositoryID: nativeTestExport}
	for attempt := range 2 {
		receipt, err := copyManagedPoint(ctx, sourceConfig, copyInput)
		if err != nil || receipt.Reused != (attempt == 1) || !receipt.ProtectedUntil.IsZero() {
			t.Fatalf("native copy %d: %+v, %v", attempt, receipt, err)
		}
	}
	archive := offsiteObjectName(point.Manifest.ID)
	filename := filepath.Join(stateDir, nativeTestExport, archive)
	published, err := os.ReadFile(filename)
	if err != nil || !bytes.HasPrefix(published, []byte("age-encryption.org/v1")) || bytes.Contains(published, disk[:40]) {
		t.Fatalf("native copy is not an encrypted archive: %v", err)
	}
	if code := nativeTestRequest(t, server, http.MethodDelete, input.Endpoint+archive, token, "", nil); code != http.StatusMethodNotAllowed {
		t.Fatalf("published archive delete returned %d", code)
	}
	stage := webDAVStagingName()
	if code := nativeTestRequest(t, server, http.MethodPut, input.Endpoint+stage, token, "", strings.NewReader("replacement")); code != http.StatusCreated {
		t.Fatalf("native stage returned %d", code)
	}
	if code := nativeTestRequest(t, server, "MOVE", input.Endpoint+stage, token, server.URL+nativeBackupPath+nativeTestOther+"/"+archive, nil); code != http.StatusForbidden {
		t.Fatalf("cross-export MOVE returned %d", code)
	}
	if code := nativeTestRequest(t, server, "MOVE", input.Endpoint+stage, token, input.Endpoint+archive, nil); code != http.StatusPreconditionFailed {
		t.Fatalf("archive replacement returned %d", code)
	}
	actual, err := os.ReadFile(filename)
	if err != nil || !bytes.Equal(actual, published) {
		t.Fatal("published archive bytes changed after overwrite attempt")
	}

	replacement := role("rotate-token", nativeTestExport, "").Token
	if code := nativeTestRequest(t, server, http.MethodGet, input.Endpoint+archive, token, "", nil); code != http.StatusUnauthorized {
		t.Fatalf("rotated token returned %d", code)
	}
	registration.Token = replacement
	register(sourceConfig, registration)
	worker := func() { role("disable-export", nativeTestExport, "") }
	request := httptest.NewRequest(http.MethodPut, input.Endpoint+webDAVStagingName(), nativeTestInterruptedUpload{beforeRead: worker})
	request.Header.Set("Authorization", "Bearer "+replacement)
	request.ContentLength = 1
	recorder := httptest.NewRecorder()
	receiver.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("disabled export published an in-flight upload: %d", recorder.Code)
	}
	role("enable-export", nativeTestExport, "")
	role("disable", "", "")
	if code := nativeTestRequest(t, server, http.MethodGet, input.Endpoint+archive, replacement, "", nil); code != http.StatusUnauthorized {
		t.Fatalf("disabled node returned %d", code)
	}
	role("enable", "", "")
	register(recoveryConfig, registration)
	keys.RepositoryID, keys.Offsite = nativeTestExport, true
	if result, err := verifyManagedPoint(ctx, recoveryConfig, keys); err != nil || result.ManifestSHA256 != point.SHA256 {
		t.Fatalf("native verification from a separate node: %+v, %v", result, err)
	}
	target := nativeTestLocalRepository(t, recoveryConfig, "ccb597ef-b291-44a1-abc2-45bd4427ea09")
	defer target.Close()
	keys.Offsite = false
	if _, err := copyManagedPoint(ctx, recoveryConfig, CopyRequest{VerificationRequest: keys, DestinationRepositoryID: "ccb597ef-b291-44a1-abc2-45bd4427ea09"}); err != nil {
		t.Fatalf("native recovery to separate local storage: %v", err)
	}
	restored, err := target.OpenPoint(keys.PointID)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if err := restored.Verify(ctx); err != nil || restored.SHA256 != point.SHA256 {
		t.Fatalf("restored point failed manifest and data verification: %v", err)
	}
}

func TestNativeBackupRebootAdmission(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root-owned backup data and credential files")
	}
	state := nativeTestPrivateDir(t)
	guard := filepath.Join(t.TempDir(), "restart")
	if _, err := configureNativeBackupNode(state, NativeBackupNodeCommand{Action: "enable"}); err != nil {
		t.Fatal(err)
	}
	export, err := configureNativeBackupNode(state, NativeBackupNodeCommand{Action: "create-export", ID: nativeTestExport, Name: "Restart test"})
	if err != nil {
		t.Fatal(err)
	}
	directory, err := openDirectory(state)
	if err != nil {
		t.Fatal(err)
	}
	defer directory.Close()
	receiver := nativeBackupReceiver{directory: directory, rebootReservation: guard}

	baseURL := "https://backup.test" + nativeBackupPath + nativeTestExport + "/"
	stage := webDAVStagingName()
	archive := nativeTestOther + ".bbh.age"
	call := func(method, name, token string, body io.Reader, length int64) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, baseURL+name, body)
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		request.ContentLength = length
		if method == "MOVE" {
			request.Header.Set("Destination", baseURL+archive)
			request.Header.Set("Overwrite", "F")
		}
		result := httptest.NewRecorder()
		receiver.ServeHTTP(result, request)
		return result
	}
	createReservation := func() {
		t.Helper()
		if err := os.WriteFile(guard, []byte("approved restart\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	createReservation()
	if reply := call(http.MethodPut, stage, export.Token, strings.NewReader("a"), 1); reply.Code != http.StatusServiceUnavailable {
		t.Fatalf("new upload during restart reservation returned %d", reply.Code)
	}
	if err := os.Remove(guard); err != nil {
		t.Fatal(err)
	}
	body := nativeTestInterruptedUpload{beforeRead: func() {
		createReservation()
		if err := checkNativeBackupTransfers(state); !errors.Is(err, ErrBusy) {
			t.Fatalf("active upload did not block the restart: %v", err)
		}
	}}
	if reply := call(http.MethodPut, stage, export.Token, body, 1); reply.Code != http.StatusCreated {
		t.Fatalf("existing upload did not finish: %d", reply.Code)
	}
	if err := checkNativeBackupTransfers(state); err != nil {
		t.Fatalf("idle receiver still blocked the restart: %v", err)
	}
	if reply := call("MOVE", stage, export.Token, nil, 0); reply.Code != http.StatusServiceUnavailable {
		t.Fatalf("new publication during restart reservation returned %d", reply.Code)
	}
	if reply := call(http.MethodGet, stage, export.Token, nil, 0); reply.Code != http.StatusServiceUnavailable {
		t.Fatalf("new download during restart reservation returned %d", reply.Code)
	}
	if reply := call(http.MethodGet, stage, "", nil, 0); reply.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous download returned %d", reply.Code)
	}
	if err := os.Remove(guard); err != nil {
		t.Fatal(err)
	}
	if reply := call("MOVE", stage, export.Token, nil, 0); reply.Code != http.StatusCreated {
		t.Fatalf("publication did not resume after canceled restart: %d", reply.Code)
	}
	if reply := call(http.MethodGet, archive, export.Token, nil, 0); reply.Code != http.StatusOK || !bytes.Equal(reply.Body.Bytes(), []byte{1}) {
		t.Fatalf("published backup did not retain its bytes: %d, %q", reply.Code, reply.Body.Bytes())
	}
}

type nativeTestInterruptedUpload struct {
	beforeRead func()
}

func (body nativeTestInterruptedUpload) Read(buffer []byte) (int, error) {
	body.beforeRead()
	buffer[0] = 1
	return 1, io.EOF
}

func nativeTestRequest(t *testing.T, server *httptest.Server, method, address, token, destination string, body io.Reader) int {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), method, address, body)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	if destination != "" {
		request.Header.Set("Destination", destination)
		request.Header.Set("Overwrite", "F")
	}
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	return response.StatusCode
}

func nativeTestLocalRepository(t *testing.T, config, id string) *Repository {
	t.Helper()
	path := nativeTestPrivateDir(t)
	if err := Initialize(path); err != nil {
		t.Fatal(err)
	}
	if err := registerManagedRepository(config, ManagedRepository{ID: id, Path: path, Name: "Local fixture"}); err != nil {
		t.Fatal(err)
	}
	repository, err := OpenRepository(path)
	if err != nil {
		t.Fatal(err)
	}
	return repository
}

func nativeTestPrivateDir(t *testing.T) string {
	t.Helper()
	path := t.TempDir()
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
	return path
}
