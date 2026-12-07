//go:build linux

package backup

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"filippo.io/age"
)

func TestPlatformMetadataGenerationIsStablePerNodeAndUTCDay(t *testing.T) {
	now := time.Date(2026, 12, 7, 23, 55, 0, 0, time.UTC)
	node := PlatformMetadataHeader{Node: "node-a"}
	clustered := PlatformMetadataHeader{Node: "node-a", Quorum: true}
	id := scheduledPlatformMetadataID(node, "repository", "recipient", now)
	if !ValidID(id) || id != scheduledPlatformMetadataID(node, "repository", "recipient", now.Add(-time.Hour)) ||
		id != scheduledPlatformMetadataID(node, "repository", "recipient", now.In(time.FixedZone("elsewhere", 7200))) {
		t.Fatal("rescheduling on the same UTC day changed the backup generation")
	}
	if id == scheduledPlatformMetadataID(node, "repository", "recipient", now.Add(time.Hour)) ||
		id == scheduledPlatformMetadataID(PlatformMetadataHeader{Node: "node-b"}, "repository", "recipient", now) ||
		id == scheduledPlatformMetadataID(node, "repository", "new-recipient", now) ||
		id == scheduledPlatformMetadataID(clustered, "repository", "recipient", now) {
		t.Fatal("another date, node or destination key reused the backup generation")
	}
}

func TestPlatformMetadataRepositoryPublishesVerifiedGeneration(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root to exercise the managed repository ownership boundary")
	}
	source, header := platformMetadataTestRoot(t, true)
	repositoryPath := t.TempDir()
	if err := os.Chmod(repositoryPath, 0700); err != nil {
		t.Fatal(err)
	}
	if err := Initialize(repositoryPath); err != nil {
		t.Fatal(err)
	}
	repository, err := OpenRepository(repositoryPath)
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	otherIdentity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	const repositoryID = "24bfea07-8410-4642-ab22-7c40c22fa733"
	const generation = "83222111-4ca7-486b-b23f-62f0606f9cb8"
	const interrupted = "64987411-cd6e-4d4a-a409-b9c0321be575"
	write := func(w io.Writer) error {
		_, err := io.WriteString(w, "PGDMP-disposable-test-database")
		return err
	}
	receipt, err := repository.capturePlatformMetadata(t.Context(), source, repositoryID, generation, header, identity.Recipient(), write)
	if err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(repositoryPath, platformMetadataShelf, generation, platformMetadataBundle)
	receiptPath := filepath.Join(filepath.Dir(archive), platformMetadataRecord)
	if receipt.Generation != generation || receipt.Repository != repositoryID || receipt.CapturedAt.IsZero() {
		t.Fatalf("invalid repository receipt: %+v", receipt)
	}
	if verified, err := VerifyPlatformMetadata(t.Context(), archive, receipt.SHA256, identity); err != nil || verified != receipt.PlatformMetadataReceipt {
		t.Fatalf("could not verify published repository archive: %+v %v", verified, err)
	}
	interruption := errors.New("test backup source stopped")
	fail := func(w io.Writer) error {
		_, _ = io.WriteString(w, "PGDMP-disposable-incomplete-data")
		return interruption
	}
	if replay, err := repository.capturePlatformMetadata(t.Context(), source, repositoryID, generation, header, identity.Recipient(), fail); err != nil || replay != receipt {
		t.Fatalf("a replay did not use the published generation: %+v, %v", replay, err)
	}
	if _, err := repository.capturePlatformMetadata(t.Context(), source, repositoryID, generation, header, otherIdentity.Recipient(), write); !errors.Is(err, ErrPlatformMetadataIntegrity) {
		t.Fatalf("conflicting replay of a generation was accepted: %v", err)
	}
	if _, err := repository.capturePlatformMetadata(t.Context(), source, repositoryID, interrupted, header, identity.Recipient(), fail); !errors.Is(err, interruption) {
		t.Fatalf("expected interruption, got %v", err)
	}
	shelfPath := filepath.Join(repositoryPath, platformMetadataShelf)
	items, err := os.ReadDir(shelfPath)
	if err != nil || len(items) != 1 || items[0].Name() != generation {
		t.Fatalf("interrupted backup left extra generations: %v, %v", items, err)
	}
	var expected uint64
	for _, name := range []string{archive, receiptPath} {
		info, err := os.Stat(name)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("backup lost private file permissions: %s: %v", name, err)
		}
		expected += uint64(info.Size())
	}
	if used, err := storedBackupBytes(t.Context(), repository.root); err != nil || used != expected {
		t.Fatalf("repository quota did not count metadata bytes: %d != %d, %v", used, expected, err)
	}
	if err := repository.configureCapacity(t.Context(), expected+48); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.capturePlatformMetadata(t.Context(), source, repositoryID, interrupted, header, identity.Recipient(), write); !errors.Is(err, ErrRepositoryCapacity) {
		t.Fatalf("a generation exceeded the quota: %v", err)
	}
	items, err = os.ReadDir(shelfPath)
	if err != nil || len(items) != 1 || items[0].Name() != generation {
		t.Fatalf("a rejected backup left extra generations: %v, %v", items, err)
	}
	if _, err := VerifyPlatformMetadata(t.Context(), archive, receipt.SHA256, identity); err != nil {
		t.Fatalf("the old generation no longer verifies: %v", err)
	}
	if _, err := repository.capturePlatformMetadata(t.Context(), source, repositoryID, "invalid", header, identity.Recipient(), write); !errors.Is(err, ErrPlatformMetadataIntegrity) {
		t.Fatalf("accepted an invalid generation ID: %v", err)
	}
}
