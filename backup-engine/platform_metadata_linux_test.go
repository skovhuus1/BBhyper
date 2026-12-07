//go:build linux

package backup

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
)

func platformMetadataTestRoot(t *testing.T, database bool) (string, PlatformMetadataHeader) {
	t.Helper()
	root := t.TempDir()
	header := PlatformMetadataHeader{Format: platformMetadataVersion, Node: "6e76568c-e569-401f-9ab0-194e98f8ab56",
		PlatformVersion: "BBHyper 0.1.0-dev.145", Database: database}
	for name, content := range map[string]string{
		"etc/bbhyper-agent/agent-id":              header.Node + "\n",
		"etc/bbhyper/version":                     header.PlatformVersion + "\n",
		"etc/bbhyper/vms/fixture.json":            `{"disk":"keep-existing-volume"}`,
		"var/lib/bbhyper/credentials/master-key":  "fixture-secret-for-management",
		"var/lib/bbhyper/content/iso/exclude.iso": "leave guest media on existing storage",
	} {
		target := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return root, header
}

func TestPlatformMetadataReadVMDefinition(t *testing.T) {
	root, header := platformMetadataTestRoot(t, false)
	active := "baf59d20-6301-428d-bbed-f42256d92eb1"
	retired := "c7dc2e79-84a9-448e-88fb-f0883b7465ce"
	definitions := filepath.Join(root, "etc/bbhyper/vms")
	if err := os.Mkdir(filepath.Join(definitions, ".deleted"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		active + ".json":                "the selected VM definition",
		retired + ".json":               "the retired VM definition",
		".deleted/" + retired + ".json": "{}",
	} {
		if err := os.WriteFile(filepath.Join(definitions, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(t.TempDir(), "backup.age")
	receipt, err := capturePlatformMetadata(t.Context(), root, bundle, header, identity.Recipient(), nil)
	if err != nil {
		t.Fatal(err)
	}
	read, vm, err := ReadPlatformVMDefinition(t.Context(), bundle, receipt.SHA256, active, identity)
	if read != receipt || string(vm.Config) != "the selected VM definition" || vm.LocalDiskIdentity != "" || err != nil {
		t.Fatalf("read a single verified definition: %+v, %q, %v", read, vm.Config, err)
	}
	if _, vm, err := ReadPlatformVMDefinition(t.Context(), bundle, receipt.SHA256, retired, identity); vm.Config != nil ||
		!errors.Is(err, ErrPlatformVMDefinitionUnavailable) {
		t.Fatalf("retired VM definition was available: %q, %v", vm.Config, err)
	}
	if _, vm, err := ReadPlatformVMDefinition(t.Context(), bundle, strings.Repeat("0", 64), active, identity); vm.Config != nil ||
		!errors.Is(err, ErrPlatformMetadataIntegrity) {
		t.Fatalf("returned unauthenticated VM definition: %q, %v", vm.Config, err)
	}
}

func TestPlatformMetadataEncryptedAndStaged(t *testing.T) {
	root, header := platformMetadataTestRoot(t, true)
	if err := os.Symlink("/etc/passwd", filepath.Join(root, "etc/bbhyper/vms/skipped.link")); err != nil {
		t.Fatal(err)
	}
	output := t.TempDir()
	bundle := filepath.Join(output, "metadata.age")
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	dump := append([]byte("PGDMP"), bytes.Repeat([]byte{0x71}, platformDatabaseChunk+37)...)
	backup, err := capturePlatformMetadata(t.Context(), root, bundle, header, identity.Recipient(),
		func(output io.Writer) error {
			_, err := output.Write(dump)
			return err
		})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(bundle)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if backup.SHA256 != hex.EncodeToString(sum[:]) || backup.Files != 4 || backup.DatabaseBytes != int64(len(dump)) ||
		bytes.Contains(data, []byte("fixture-secret-for-management")) {
		t.Fatalf("unexpected encrypted backup result: %+v", backup)
	}
	verified, err := VerifyPlatformMetadata(t.Context(), bundle, backup.SHA256, identity)
	if err != nil || verified != backup {
		t.Fatalf("verify the original: %+v: %v", verified, err)
	}

	staging := filepath.Join(output, "staged")
	receipt, err := StagePlatformMetadata(t.Context(), bundle, backup.SHA256, staging, identity)
	if err != nil || receipt != backup {
		t.Fatalf("stage the original: %+v: %v", receipt, err)
	}
	checkStagedFile := func(name string, expected []byte) {
		t.Helper()
		target := filepath.Join(staging, name)
		info, err := os.Stat(target)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("unexpected permissions for %s: %v", name, err)
		}
		actual, err := os.ReadFile(target)
		if err != nil || !bytes.Equal(actual, expected) {
			t.Fatalf("staging changed %s: %v", name, err)
		}
	}
	checkStagedFile(platformDatabaseFile, dump)
	checkStagedFile("node/var/lib/bbhyper/credentials/master-key", []byte("fixture-secret-for-management"))
	info, err := os.Stat(staging)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("staging directory is not private: %v", err)
	}
	for _, name := range []string{"node/etc/bbhyper/vms/skipped.link", "node/var/lib/bbhyper/content/iso/exclude.iso"} {
		if _, err := os.Lstat(filepath.Join(staging, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s was unexpectedly staged: %v", name, err)
		}
	}
	if _, err := StagePlatformMetadata(t.Context(), bundle, backup.SHA256, staging, identity); !errors.Is(err, os.ErrExist) {
		t.Fatalf("replacing an existing stage: %v", err)
	}
	if _, err := StagePlatformMetadata(t.Context(), bundle, strings.Repeat("0", 64),
		filepath.Join(output, "rejected"), identity); !errors.Is(err, ErrPlatformMetadataIntegrity) {
		t.Fatalf("accepted an untrusted digest: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(output, "rejected")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("published an unauthenticated stage: %v", err)
	}
	data[len(data)-1] ^= 0x80
	damaged := filepath.Join(output, "damaged.age")
	if err := os.WriteFile(damaged, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyPlatformMetadata(t.Context(), damaged, backup.SHA256, identity); !errors.Is(err, ErrPlatformMetadataIntegrity) {
		t.Fatalf("accepted a damaged archive: %v", err)
	}
}

func TestPlatformMetadataFailedCapturePreservesArchive(t *testing.T) {
	root, header := platformMetadataTestRoot(t, true)
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	output := t.TempDir()
	bundle := filepath.Join(output, "metadata.age")
	if err := os.WriteFile(bundle, []byte("existing backup"), 0600); err != nil {
		t.Fatal(err)
	}
	failed := errors.New("backup source is unavailable")
	dump := func(writer io.Writer) error {
		_, _ = io.WriteString(writer, "PGDMP-partial")
		return failed
	}
	if _, err := capturePlatformMetadata(t.Context(), root, bundle, header, identity.Recipient(), dump); !errors.Is(err, failed) {
		t.Fatalf("expected the original export failure: %v", err)
	}
	dump = func(writer io.Writer) error {
		_, err := io.WriteString(writer, "PGDMP-complete")
		return err
	}
	if _, err := capturePlatformMetadata(t.Context(), root, bundle, header, identity.Recipient(), dump); !errors.Is(err, os.ErrExist) {
		t.Fatalf("overwriting a published backup: %v", err)
	}
	if actual, err := os.ReadFile(bundle); err != nil || string(actual) != "existing backup" {
		t.Fatalf("the existing backup was changed: %v", err)
	}
	if leftovers, err := filepath.Glob(filepath.Join(output, ".bbh-metadata-*")); err != nil || len(leftovers) != 0 {
		t.Fatalf("unpublished artifacts remain: %v: %v", leftovers, err)
	}
}

func TestNativePlatformMetadataPostgres(t *testing.T) {
	source := os.Getenv("BBHYPER_TEST_METADATA_POSTGRES_SOURCE")
	target := os.Getenv("BBHYPER_TEST_METADATA_POSTGRES_TARGET")
	if source == "" || target == "" {
		t.Skip("requires two disposable PostgreSQL 17 containers supplied by the test runner")
	}
	if source == target {
		t.Fatal("the restore must use a separate PostgreSQL instance")
	}
	root, header := platformMetadataTestRoot(t, true)
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	run := func(container string, input io.Reader, args ...string) string {
		t.Helper()
		command := exec.CommandContext(t.Context(), "docker", append([]string{"exec", "-i", container}, args...)...)
		command.Stdin = input
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("PostgreSQL fixture %s: %v: %s", args[0], err, output)
		}
		return strings.TrimSpace(string(output))
	}
	run(source, nil, "createdb", "-U", "postgres", "bbhyper_source")
	run(target, nil, "createdb", "-U", "postgres", "bbhyper_recovered")
	run(source, nil, "psql", "-X", "-U", "postgres", "-d", "bbhyper_source", "-v", "ON_ERROR_STOP=1", "-c",
		"create table assignments (vm text primary key, disk text, policy text); insert into assignments values ('test-vm','existing-pool','backup-admin')")
	output := t.TempDir()
	bundle := filepath.Join(output, "metadata.age")
	receipt, err := capturePlatformMetadata(t.Context(), root, bundle, header, identity.Recipient(),
		func(w io.Writer) error {
			command := exec.CommandContext(t.Context(), "docker", "exec", "-i", source,
				"pg_dump", "-U", "postgres", "--no-password", "--format=custom", "bbhyper_source")
			command.Stdout = w
			return command.Run()
		})
	if err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(output, "stage")
	if _, err := StagePlatformMetadata(t.Context(), bundle, receipt.SHA256, staging, identity); err != nil {
		t.Fatal(err)
	}
	dump, err := os.Open(filepath.Join(staging, platformDatabaseFile))
	if err != nil {
		t.Fatal(err)
	}
	defer dump.Close()
	run(target, dump, "pg_restore", "-U", "postgres", "--exit-on-error", "--single-transaction", "-d", "bbhyper_recovered")
	if got := run(target, nil, "psql", "-XAt", "-U", "postgres", "-d", "bbhyper_recovered", "-c", "select * from assignments"); got != "test-vm|existing-pool|backup-admin" {
		t.Fatalf("the restored database did not preserve the mapping: %q", got)
	}
	t.Log("BBHYPER_METADATA_POSTGRES_RESTORED Verified encrypted node metadata and restored the management database on a separate PostgreSQL instance")
}
