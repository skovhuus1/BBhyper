//go:build linux

package compute

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
	"virtualization-platform/cluster-engine"
)

func TestNativeLiveMigrationTLSCredentials(t *testing.T) {
	fixture := readLiveMigrationFixture(t, "source")
	if fixture.action != "issue-tls" {
		t.Fatalf("invalid TLS fixture action %q", fixture.action)
	}
	var prepared liveMigrationSourceRecord
	if err := readPrivateJobRecord(fixture.journal, liveMigrationSourcePreparationName(fixture.input.Handoff), &prepared); err != nil {
		t.Fatal(err)
	}
	sourceVM := prepared.Request
	if sourceVM.Handoff != fixture.input.Handoff || sourceVM.Invocation != fixture.input.Invocation {
		t.Fatal("source preparation is for another handoff or invocation")
	}
	target := sourceVM
	target.Invocation = os.Getenv("BBHYPER_TEST_MIGRATION_TARGET_INVOCATION")
	targetUnit := os.Getenv("BBHYPER_TEST_MIGRATION_TARGET_UNIT")
	targetSocket := os.Getenv("BBHYPER_TEST_MIGRATION_TARGET_MONITOR")
	keyDirectory := filepath.Join(fixture.journal, "host-keys")
	if err := os.MkdirAll(keyDirectory, 0700); err != nil {
		t.Fatal(err)
	}
	prepareSource := func(pid int32) (*LiveMigrationTLSIdentity, error) {
		return prepareLiveMigrationTLSIdentity(t.Context(), keyDirectory, sourceVM, false, fixture.socket, fixture.unit, pid)
	}
	prepareTarget := func() (*LiveMigrationTLSIdentity, error) {
		return prepareLiveMigrationTLSIdentity(t.Context(), keyDirectory, target, true, targetSocket, targetUnit, 0)
	}
	if _, err := prepareSource(prepared.PID + 1); !errors.Is(err, cluster.ErrOwnershipConflict) {
		t.Fatalf("prepared TLS for another source process: %v", err)
	}
	sender, err := prepareSource(prepared.PID)
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("BBHYPER_TEST_MIGRATION_TLS_REPLACEMENT") == "1" {
		if _, err := prepareTarget(); !errors.Is(err, cluster.ErrOwnershipConflict) {
			t.Fatalf("the replacement adopted another invocation's key: %v", err)
		}
		// The fixture already stopped the old receiver. Discard its key so it
		// can test a different receiver while retaining the same source.
		if err := clearLiveMigrationTLSKey(keyDirectory, target.Handoff, true); err != nil {
			t.Fatal(err)
		}
	}
	receiver, err := prepareTarget()
	if err != nil {
		t.Fatal(err)
	}
	source, destination := sender.Request(), receiver.Request()
	for _, entry := range []struct {
		request LiveMigrationTLSRequest
		retry   func() (*LiveMigrationTLSIdentity, error)
	}{
		{source, func() (*LiveMigrationTLSIdentity, error) { return prepareSource(prepared.PID) }},
		{destination, prepareTarget},
	} {
		recovered, err := entry.retry()
		if err != nil || !bytes.Equal(recovered.Request().CSR, entry.request.CSR) {
			t.Fatalf("a retry returned a different request for the same process: %v", err)
		}
	}
	client, server, err := SignLiveMigrationTLS(source, destination)
	if err != nil {
		t.Fatal(err)
	}
	credentials := filepath.Join(fixture.journal, "tls-"+target.Invocation)
	if err := os.Mkdir(credentials, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(role string, identity *LiveMigrationTLSIdentity, signed LiveMigrationTLSCertificate) {
		t.Helper()
		path := filepath.Join(credentials, role)
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		directory, err := os.OpenRoot(path)
		if err != nil {
			t.Fatal(err)
		}
		defer directory.Close()
		if err := identity.writeCredentials(directory, signed); err != nil {
			t.Fatal(err)
		}
	}
	write("client", sender, client)
	write("server", receiver, server)
	for name, input := range map[string]LiveMigrationStream{
		"client": {Local: sourceVM, Peer: target, TLS: client, PeerCertificate: server.Certificate},
		"server": {Local: target, Peer: sourceVM, Receiving: true, TLS: server, PeerCertificate: client.Certificate},
	} {
		if err := writePrivateJobRecord(credentials, name+".json", input); err != nil {
			t.Fatal(err)
		}
	}
	if os.Getenv("BBHYPER_TEST_MIGRATION_CREDENTIAL_PERMISSIONS") == "1" {
		checkLiveMigrationCredentialPermissions(t, sender, client)
	}
	if os.Getenv("BBHYPER_TEST_MIGRATION_WRONG_AUTHORITY") == "1" {
		otherClient, _, err := SignLiveMigrationTLS(source, destination)
		if err != nil {
			t.Fatal(err)
		}
		write("other-client", sender, otherClient)
	}
	if err := os.WriteFile(filepath.Join(credentials, "target-name"), []byte(destination.DNSName()), 0600); err != nil {
		t.Fatal(err)
	}
}

func checkLiveMigrationCredentialPermissions(t *testing.T, sender *LiveMigrationTLSIdentity, signed LiveMigrationTLSCertificate) {
	t.Helper()
	parent, err := os.MkdirTemp("/run", "bbh-migration-permissions-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(parent) })
	if err := os.Chmod(parent, 0711); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(parent, "peer")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	const owner, other uint32 = 65534, 65533
	if err := installLiveMigrationQEMUCredentials(path, sender, signed, &unix.Ucred{Uid: owner, Gid: owner}); err != nil {
		t.Fatal(err)
	}
	for _, uid := range []uint32{owner, other} {
		probe := exec.CommandContext(t.Context(), "/usr/bin/test", "-r", filepath.Join(path, "client-key.pem"))
		probe.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uid, Gid: uid}}
		err := probe.Run()
		if uid == owner && err != nil {
			t.Fatalf("QEMU's unprivileged user could not read its credential: %v", err)
		}
		if uid == other {
			var denied *exec.ExitError
			if !errors.As(err, &denied) || denied.ExitCode() != 1 {
				t.Fatalf("another unprivileged user could read the credential: %v", err)
			}
		}
	}
}

func TestNativeLiveMigrationTLSCleanup(t *testing.T) {
	fixture := readLiveMigrationFixture(t, "source")
	if fixture.action != "clean-tls" {
		t.Fatalf("invalid TLS fixture action %q", fixture.action)
	}
	directory := filepath.Join(fixture.journal, "host-keys")
	for _, role := range []bool{true, false} {
		path := filepath.Join(directory, liveMigrationTLSKeyName(fixture.input.Handoff, role))
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("missing private TLS key record for receiving=%v: %v", role, err)
		}
		for range 2 {
			if err := clearLiveMigrationTLSKey(directory, fixture.input.Handoff, role); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("cleanup did not remove the selected key: %v", err)
		}
	}
}

func TestNativeQMPMigrationEndpoint(t *testing.T) {
	descriptor := os.Getenv("BBHYPER_TEST_QMP_MIGRATION_FD")
	if descriptor == "" {
		t.Skip("run the live migration KVM probe to pass a connected socket and monitor")
	}
	fd, err := strconv.Atoi(descriptor)
	if err != nil || fd < 3 {
		t.Fatal("invalid migration descriptor")
	}
	stream := os.NewFile(uintptr(fd), "migration")
	if stream == nil {
		t.Fatal("migration descriptor is unavailable")
	}
	defer stream.Close()
	socket := os.Getenv("BBHYPER_TEST_QMP_MIGRATION_MONITOR")
	if bundle := os.Getenv("BBHYPER_TEST_QMP_MIGRATION_BUNDLE"); bundle != "" {
		testNativeLiveMigrationStream(t, stream, socket, bundle)
		return
	}
	endpoint := liveMigrationEndpoint{
		incoming:        os.Getenv("BBHYPER_TEST_QMP_MIGRATION_ROLE") == "target",
		operationID:     os.Getenv("BBHYPER_TEST_QMP_MIGRATION_OPERATION"),
		credentials:     os.Getenv("BBHYPER_TEST_QMP_MIGRATION_CREDS"),
		destinationName: os.Getenv("BBHYPER_TEST_QMP_MIGRATION_NAME"),
	}
	if err := withMonitor(t.Context(), socket, func(monitor *qmp) error {
		return monitor.startLiveMigration(stream, endpoint)
	}); err != nil {
		t.Fatal(err)
	}
}

func testNativeLiveMigrationStream(t *testing.T, stream *os.File, socket, bundle string) {
	t.Helper()
	data, err := os.ReadFile(bundle)
	if err != nil {
		t.Fatal(err)
	}
	var input LiveMigrationStream
	if err := json.Unmarshal(data, &input); err != nil || !input.Valid() {
		t.Fatalf("invalid stream test bundle: %v", err)
	}
	journal := filepath.Dir(filepath.Dir(bundle))
	runtime := filepath.Join(journal, "host-runtime")
	if err := os.Mkdir(runtime, 0711); err != nil && !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	if err := os.Chmod(runtime, 0711); err != nil {
		t.Fatal(err)
	}
	var prepared liveMigrationSourceRecord
	if err := readPrivateJobRecord(journal, liveMigrationSourcePreparationName(input.Local.Handoff), &prepared); err != nil {
		t.Fatal(err)
	}
	unit := os.Getenv("BBHYPER_TEST_QMP_MIGRATION_UNIT")
	keys := filepath.Join(journal, "host-keys")
	start := func(request LiveMigrationStream) error {
		return startLiveMigrationStream(t.Context(), request, stream, runtime, keys, socket, unit, prepared.PID, nil)
	}
	wrongPeer := input
	wrongPeer.Peer.Invocation = strings.Repeat("d", 32)
	if err := start(wrongPeer); !errors.Is(err, ErrLiveMigrationTLSIdentity) {
		t.Fatalf("accepted a stream with another peer invocation: %v", err)
	}
	wrongLocal := input
	wrongLocal.Local.Invocation = strings.Repeat("e", 32)
	if err := start(wrongLocal); !errors.Is(err, cluster.ErrOwnershipConflict) {
		t.Fatalf("accepted a stream with another local invocation: %v", err)
	}
	if err := start(input); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(liveMigrationCredentialPath(runtime, input.Local.Handoff, input.Receiving)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("QEMU's temporary credential directory was retained: %v", err)
	}
}
