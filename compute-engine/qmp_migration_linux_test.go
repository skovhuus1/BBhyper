//go:build linux

package compute

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestNativeLiveMigrationTLSCredentials(t *testing.T) {
	fixture := readLiveMigrationFixture(t, "source")
	if fixture.action != "issue-tls" {
		t.Fatalf("invalid TLS fixture action %q", fixture.action)
	}
	target := fixture.input
	target.Invocation = os.Getenv("BBHYPER_TEST_MIGRATION_TARGET_INVOCATION")
	sender, receiver := newMigrationTLSFixture(t, fixture.input, target)
	source, destination := sender.Request(), receiver.Request()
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
