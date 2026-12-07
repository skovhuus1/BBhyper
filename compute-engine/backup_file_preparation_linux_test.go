package compute

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
)

func TestOffsiteFileExpiryPreservesInUseCache(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the recovery cache requires a private root-owned directory")
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	source := backup.VerificationRequest{
		RepositoryID: NewID(), PointID: NewID(), ManifestSHA256: strings.Repeat("a", 64), Offsite: true,
	}
	prepare := func(created time.Time) string {
		t.Helper()
		id := NewID()
		dir := filepath.Join(root, id)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		receipt := backup.FilePreparationReceipt{VerificationRequest: source, ID: id, PreparedAt: created,
			ExpiresAt: created.Add(backup.FilePreparationLifetime), Disks: backup.VerifiedBackupDisks{SystemBytes: 512}}
		if err := writePrivateJobRecord(dir, "receipt.json", receipt); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	expired := prepare(now.Add(-time.Hour))
	active := prepare(now)
	borrowed, err := lockBackupFileCache(expired, unix.LOCK_SH)
	if err != nil {
		t.Fatal(err)
	}
	defer borrowed.Close()
	if err := expireBackupFileCache(root, now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(expired); err != nil {
		t.Fatalf("expiry removed a copy that was being read: %v", err)
	}
	if err := borrowed.Close(); err != nil {
		t.Fatal(err)
	}
	if err := expireBackupFileCache(root, now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(expired); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expiry did not remove the released copy: %v", err)
	}
	if _, err := os.Stat(active); err != nil {
		t.Fatalf("expiry removed a still-valid copy: %v", err)
	}
}
