//go:build linux

package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
)

func TestNativePlatformMetadataBackupNode(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root on a disposable host")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		requireOffsiteTest(t, err)
	}
	state := nativeTestPrivateDir(t)
	_, err := configureNativeBackupNode(state, NativeBackupNodeCommand{Action: "enable"})
	must(err)
	directory, err := openDirectory(state)
	must(err)
	defer directory.Close()
	server := httptest.NewUnstartedServer(nativeBackupReceiver{directory: directory})
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	authority := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	recoveryKey, err := age.GenerateX25519Identity()
	must(err)

	const quota = 1 << 30
	const metadataRoom = 256 << 10
	newExport := func(id string, quota uint64) WebDAVRegistrationRequest {
		result, err := configureNativeBackupNode(state, NativeBackupNodeCommand{
			Action: "create-export", ID: id, Name: "Metadata fixture", LimitBytes: quota,
		})
		must(err)
		return WebDAVRegistrationRequest{WebDAVConnectionRequest: WebDAVConnectionRequest{
			RepositoryID: id, Endpoint: server.URL + nativeBackupPath + id + "/", Native: true,
			CertificateAuthority: authority, WebDAVCredentials: WebDAVCredentials{Token: result.Token},
		}, Name: "Metadata fixture", RecoveryIdentity: recoveryKey.String()}
	}
	request := newExport(nativeTestExport, quota)
	other := newExport(nativeTestOther, quota)
	// Reserve logical space with a sparse VM archive to test the shared quota.
	existingName := offsiteObjectName("6000198b-5239-4bf3-a33b-1eda66fad783")
	existingArchive, err := os.OpenFile(filepath.Join(state, nativeTestExport, existingName), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	must(err)
	must(existingArchive.Truncate(quota - metadataRoom))
	must(existingArchive.Close())
	sender, recovery := nativeTestPrivateDir(t), nativeTestPrivateDir(t)
	_, err = registerWebDAVRepository(ctx, sender, request)
	must(err)
	_, err = registerWebDAVRepository(ctx, recovery, request)
	must(err)

	const generation = "35ee9531-24ad-4ba7-9951-46f8feac44f4"
	const interrupted = "74588e4e-7ddc-4c36-abaf-a1edeaef0c44"
	source, header := platformMetadataTestRoot(t, true)
	offline, err := age.GenerateX25519Identity()
	must(err)
	payload := append([]byte("PGDMP-native-node-fixture"), bytes.Repeat([]byte{0x71}, 32<<10)...)
	write := func(output io.Writer) error {
		_, err := output.Write(payload)
		return err
	}
	capture := func(id string, dump func(io.Writer) error) (RepositoryMetadataReceipt, error) {
		return captureNativePlatformMetadata(ctx, sender, source, nativeTestExport, id, header, offline.Recipient(), dump)
	}
	receipt, err := capture(generation, write)
	must(err)
	archiveName := generation + platformMetadataBundleSuffix
	path := filepath.Join(state, nativeTestExport, archiveName)
	raw, err := os.ReadFile(path)
	must(err)
	if receipt.Generation != generation || receipt.Repository != nativeTestExport ||
		receipt.DatabaseBytes != int64(len(payload)) || bytes.Contains(raw, payload) {
		t.Fatalf("unexpected receipt or unencrypted server file: %+v", receipt)
	}
	stop := errors.New("stop before publication")
	fail := func(output io.Writer) error {
		_, _ = io.WriteString(output, "PGDMP-partial")
		return stop
	}
	if replay, err := capture(generation, fail); err != nil || replay != receipt {
		t.Fatalf("did not reuse the original generation: %+v %v", replay, err)
	}
	if _, err := capture(interrupted, fail); !errors.Is(err, stop) {
		t.Fatalf("interrupted upload accepted: %v", err)
	}
	if _, err := capture(interrupted, func(output io.Writer) error {
		_, err := output.Write(bytes.Repeat([]byte{'a'}, metadataRoom))
		return err
	}); !errors.Is(err, ErrWebDAVPublication) {
		t.Fatalf("exceeded the receiver's quota: %v", err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	must(err)
	if len(entries) != 2 || entries[0].Name() != archiveName || entries[1].Name() != existingName {
		t.Fatalf("failed captures left unexpected receiver files: %v", entries)
	}
	remote, err := openNativePlatformMetadataTarget(ctx, recovery, nativeTestExport)
	must(err)
	defer remote.close()
	free, err := remote.available()
	must(err)
	if free == nil || *free != metadataRoom-uint64(len(raw)) {
		t.Fatalf("the receiver did not count the metadata archive towards the export quota: %v", free)
	}

	if status := nativeTestRequest(t, server, http.MethodGet, request.Endpoint+archiveName, other.Token, "", nil); status != http.StatusUnauthorized {
		t.Fatalf("a foreign export token returned %d for the metadata bundle", status)
	}
	if status := nativeTestRequest(t, server, http.MethodDelete, request.Endpoint+archiveName, request.Token, "", nil); status != http.StatusMethodNotAllowed {
		t.Fatalf("delete returned %d for a published backup", status)
	}
	stage := webDAVStagingName()
	if status := nativeTestRequest(t, server, http.MethodPut, request.Endpoint+stage, request.Token, "", strings.NewReader("replacement")); status != http.StatusCreated {
		t.Fatalf("staging a replacement returned %d", status)
	}
	if status := nativeTestRequest(t, server, "MOVE", request.Endpoint+stage, request.Token, request.Endpoint+archiveName, nil); status != http.StatusPreconditionFailed {
		t.Fatalf("replacing a metadata backup returned %d", status)
	}
	must(remote.remove(stage))

	work := t.TempDir()
	archive := filepath.Join(work, "backup.age")
	fetch := func(digest, output string) (RepositoryMetadataReceipt, error) {
		return fetchNativePlatformMetadata(ctx, recovery, nativeTestExport, generation, digest, output)
	}
	if _, err := fetch(strings.Repeat("0", 64), archive); !errors.Is(err, ErrPlatformMetadataIntegrity) {
		t.Fatalf("ignored the trusted checksum: %v", err)
	}
	if recovered, err := fetch(receipt.SHA256, archive); err != nil || recovered != receipt {
		t.Fatalf("recovery host could not retrieve the archive: %+v %v", recovered, err)
	}
	staging := filepath.Join(work, "recovered")
	_, err = StagePlatformMetadata(ctx, archive, receipt.SHA256, staging, offline)
	must(err)
	restored, err := os.ReadFile(filepath.Join(staging, platformDatabaseFile))
	must(err)
	if !bytes.Equal(restored, payload) {
		t.Fatal("restored a different database")
	}
	if _, err := fetch(receipt.SHA256, archive); !errors.Is(err, os.ErrExist) {
		t.Fatalf("a previous recovery was overwritten: %v", err)
	}
	raw[0] ^= 0x80
	must(os.WriteFile(path, raw, 0600))
	if _, err := fetch(receipt.SHA256, filepath.Join(work, "corrupt.age")); !errors.Is(err, ErrPlatformMetadataIntegrity) {
		t.Fatalf("retrieved a modified archive: %v", err)
	}
	t.Log("BBHYPER_METADATA_NATIVE_NODE_RECOVERY_OK Verified authenticated transfer, quota, replay, immutability and recovery")

	if script, binary := os.Getenv("BBHYPER_TEST_METADATA_TIMER"), os.Getenv("BBHYPER_TEST_METADATA_COMPUTE"); script != "" && binary != "" {
		id := "6640ce59-398c-4fb9-96f6-c8e132d6ddde"
		timer := newExport(id, quota)
		raw, err := json.Marshal(timer)
		must(err)
		profile := filepath.Join(work, "timer.json")
		must(os.WriteFile(profile, raw, 0600))
		output := runOffsiteTestCommand(t, ctx, "/bin/bash", script, binary, "--backup-node", profile)
		if !bytes.Contains(output, []byte("BBHYPER_METADATA_TIMER_NATIVE_NODE_OK")) {
			t.Fatalf("systemd did not publish and fetch the native backup:\n%s", output)
		}
		archives, err := filepath.Glob(filepath.Join(state, id, "*"+platformMetadataBundleSuffix))
		must(err)
		if len(archives) != 1 {
			t.Fatalf("the backup timer left more than one generation: %v", archives)
		}
		t.Log("BBHYPER_METADATA_TIMER_NATIVE_NODE_OK Verified a real timer, CLI registration, idempotent retry and fetch")
	}
}
