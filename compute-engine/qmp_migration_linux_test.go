//go:build linux

package compute

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"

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
	endpoint := liveMigrationEndpoint{
		incoming:        os.Getenv("BBHYPER_TEST_QMP_MIGRATION_ROLE") == "target",
		operationID:     os.Getenv("BBHYPER_TEST_QMP_MIGRATION_OPERATION"),
		credentials:     os.Getenv("BBHYPER_TEST_QMP_MIGRATION_CREDS"),
		destinationName: os.Getenv("BBHYPER_TEST_QMP_MIGRATION_NAME"),
	}
	if err := startQEMULiveMigration(t.Context(), os.Getenv("BBHYPER_TEST_QMP_MIGRATION_MONITOR"), stream, endpoint); err != nil {
		t.Fatal(err)
	}
}
