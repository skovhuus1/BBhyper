//go:build linux

package compute

import (
	"os"
	"strconv"
	"testing"
)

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
