//go:build linux

package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
)

func TestNativePlatformMetadataSFTP(t *testing.T) {
	server := os.Getenv("BBHYPER_TEST_SFTP_SERVER")
	if server == "" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable Linux filesystem with openssh-sftp-server")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	work := t.TempDir()
	destination := filepath.Join(work, "server")
	must(os.Mkdir(destination, 0700))
	host, port, fingerprint, credentials := startSFTPFixture(t, ctx, server, destination)
	sshKey := filepath.Join(work, "ssh-key")
	must(os.WriteFile(sshKey, credentials, 0600))
	repositoryIdentity := filepath.Join(work, "repository.age-key")
	_, err := GenerateOffsiteRecoveryKey(repositoryIdentity)
	must(err)

	const repository = "fd2bb802-dfd0-43f9-8ee8-d6aba0552af8"
	const generation = "174da942-557c-486d-8065-67308e357459"
	const interrupted = "64987411-cd6e-4d4a-a409-b9c0321be575"
	profile := sftpRepositoryProfile{ID: repository, Name: "Metadata SFTP fixture",
		Host: host, Port: port, User: "fixture", HostFingerprint: fingerprint, RemotePath: destination,
		SSHKeyFile: sshKey, IdentityFile: repositoryIdentity}
	sender, receiver := filepath.Join(work, "sender"), filepath.Join(work, "receiver")
	must(registerSFTPRepository(ctx, sender, profile))
	password := filepath.Join(work, "sftp-password")
	must(os.WriteFile(password, []byte("fixture-password\n"), 0600))
	profile.SSHKeyFile, profile.PasswordFile = "", password
	must(registerSFTPRepository(ctx, receiver, profile))

	source, header := platformMetadataTestRoot(t, true)
	offline, err := age.GenerateX25519Identity()
	must(err)
	dump := []byte("PGDMP-disposable-test-database")
	write := func(w io.Writer) error {
		_, err := w.Write(dump)
		return err
	}
	receipt, err := captureSFTPPlatformMetadata(ctx, sender, source, repository, generation, header, offline.Recipient(), write)
	must(err)
	if receipt.Generation != generation || receipt.Repository != repository || receipt.DatabaseBytes != int64(len(dump)) {
		t.Fatalf("invalid SFTP receipt: %+v", receipt)
	}
	stopped := errors.New("SFTP capture interrupted")
	fail := func(w io.Writer) error {
		_, _ = io.WriteString(w, "PGDMP-incomplete")
		return stopped
	}
	if replay, err := captureSFTPPlatformMetadata(ctx, sender, source, repository, generation, header, offline.Recipient(), fail); err != nil || replay != receipt {
		t.Fatalf("the SFTP replay did not use the published generation: %+v %v", replay, err)
	}
	if _, err := captureSFTPPlatformMetadata(ctx, sender, source, repository, interrupted, header, offline.Recipient(), fail); !errors.Is(err, stopped) {
		t.Fatalf("expected interruption, got %v", err)
	}
	entries, err := os.ReadDir(destination)
	must(err)
	if len(entries) != 2 || entries[0].Name() != sftpRepositoryMarker || entries[1].Name() != platformSFTPGenerationPrefix+generation {
		t.Fatalf("an incomplete SFTP generation was left behind: %v", entries)
	}
	archive := filepath.Join(work, "recovered.age")
	if _, err := fetchSFTPPlatformMetadata(ctx, receiver, repository, generation, strings.Repeat("0", 64), archive); !errors.Is(err, ErrPlatformMetadataIntegrity) {
		t.Fatalf("accepted a recovery receipt with a different digest: %v", err)
	}
	if actual, err := fetchSFTPPlatformMetadata(ctx, receiver, repository, generation, receipt.SHA256, archive); err != nil || actual != receipt {
		t.Fatalf("fetch using the independent registration: %+v %v", actual, err)
	}
	staging := filepath.Join(work, "private-recovery")
	_, err = StagePlatformMetadata(ctx, archive, receipt.SHA256, staging, offline)
	must(err)
	actual, err := os.ReadFile(filepath.Join(staging, platformDatabaseFile))
	if err != nil || !bytes.Equal(actual, dump) {
		t.Fatalf("the offline age identity could not recover the original database: %v", err)
	}
	if _, err := fetchSFTPPlatformMetadata(ctx, receiver, repository, generation, receipt.SHA256, archive); !errors.Is(err, os.ErrExist) {
		t.Fatalf("a fetch replaced an existing recovery file: %v", err)
	}
	remoteArchive := filepath.Join(destination, platformSFTPGenerationPrefix+generation, platformMetadataBundle)
	encrypted, err := os.ReadFile(remoteArchive)
	must(err)
	encrypted[len(encrypted)-1] ^= 0x80
	must(os.WriteFile(remoteArchive, encrypted, 0600))
	if _, err := fetchSFTPPlatformMetadata(ctx, receiver, repository, generation, receipt.SHA256, filepath.Join(work, "damaged.age")); !errors.Is(err, ErrPlatformMetadataIntegrity) {
		t.Fatalf("fetched a modified encrypted backup: %v", err)
	}
	if _, err := captureSFTPPlatformMetadata(ctx, sender, source, repository, generation, header, offline.Recipient(), write); !errors.Is(err, ErrPlatformMetadataIntegrity) {
		t.Fatalf("replayed a modified existing generation: %v", err)
	}
	t.Log("BBHYPER_METADATA_SFTP_RECOVERY_OK Verified SFTP publication, idempotency, interruption and recovery with a separate login")
	if script, binary := os.Getenv("BBHYPER_TEST_METADATA_TIMER"), os.Getenv("BBHYPER_TEST_METADATA_COMPUTE"); script != "" && binary != "" {
		profile.ID = "24bfea07-8410-4642-ab22-7c40c22fa733"
		profile.RemotePath = filepath.Join(destination, "scheduler")
		must(os.Mkdir(profile.RemotePath, 0700))
		raw, err := json.Marshal(profile)
		must(err)
		profileFile := filepath.Join(work, "scheduler.sftp.json")
		must(os.WriteFile(profileFile, raw, 0600))
		command := exec.CommandContext(ctx, "bash", script, binary, profileFile)
		output, err := command.CombinedOutput()
		if err != nil || !bytes.Contains(output, []byte("BBHYPER_METADATA_TIMER_SFTP_OK")) ||
			!bytes.Contains(output, []byte("BBHYPER_METADATA_LEGACY_UNIT_UPGRADE_OK")) {
			t.Fatalf("the real metadata timer did not publish and fetch the SFTP backup: %v\n%s", err, output)
		}
		t.Log("BBHYPER_METADATA_LEGACY_UNIT_UPGRADE_OK Replaced the distributed local-only unit and preserved the customized copy")
		t.Log("BBHYPER_METADATA_TIMER_SFTP_OK Real systemd timer published an SFTP backup with an idempotent retry and verified fetch")
	}
}
