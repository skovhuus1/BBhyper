//go:build linux

package backup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
)

func testMountedPlatformMetadataOnHost(t *testing.T, repository, share string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	probe, err := os.Executable()
	requireOffsiteTest(t, err)
	args := []string{
		"--quiet", "--collect", "--wait", "--pipe", "--service-type=exec",
		"--property=TimeoutStartSec=80s",
		"--setenv=BBHYPER_TEST_METADATA_MOUNTED_ID=" + repository,
		"--setenv=BBHYPER_TEST_METADATA_MOUNTED_SHARE=" + share,
	}
	if script := os.Getenv("BBHYPER_TEST_METADATA_TIMER"); script != "" {
		args = append(args, "--setenv=BBHYPER_TEST_METADATA_TIMER="+script)
	}
	if binary := os.Getenv("BBHYPER_TEST_METADATA_COMPUTE"); binary != "" {
		args = append(args, "--setenv=BBHYPER_TEST_METADATA_COMPUTE="+binary)
	}
	args = append(args, "--", probe, "-test.v", "-test.run", "^TestNativePlatformMetadataMounted$", "-test.timeout", "75s")
	out := runOffsiteTestCommand(t, ctx, "/usr/bin/systemd-run", args...)
	if !bytes.Contains(out, []byte("BBHYPER_METADATA_MOUNTED_RECOVERY_OK")) {
		t.Fatalf("the registered mount was not exercised:\n%s", out)
	}
	t.Log(string(out))
}

func TestNativePlatformMetadataMounted(t *testing.T) {
	repository := os.Getenv("BBHYPER_TEST_METADATA_MOUNTED_ID")
	share := os.Getenv("BBHYPER_TEST_METADATA_MOUNTED_SHARE")
	if repository == "" || share == "" || os.Geteuid() != 0 {
		t.Skip("requires a disposable host with a registered NFS or SMB share")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 70*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		requireOffsiteTest(t, err)
	}
	must(ValidateRegisteredPlatformMetadataTarget(ctx, repository))

	const generation = "174da942-557c-486d-8065-67308e357459"
	const interrupted = "64987411-cd6e-4d4a-a409-b9c0321be575"
	bundle := filepath.Join(share, generation+mountedPlatformMetadataSuffix)
	incomplete := filepath.Join(share, interrupted+mountedPlatformMetadataSuffix)
	for _, path := range []string{bundle, incomplete} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("existing fixture backup at %s: %v", path, err)
		}
	}
	t.Cleanup(func() {
		_ = os.Remove(bundle)
		_ = os.Remove(incomplete)
	})
	source, header := platformMetadataTestRoot(t, true)
	offline, err := age.GenerateX25519Identity()
	must(err)
	payload := []byte("PGDMP-metadata-from-the-disposable-nas-proof")
	write := func(w io.Writer) error {
		_, err := w.Write(payload)
		return err
	}
	capture := func(id string, dump func(io.Writer) error) (RepositoryMetadataReceipt, error) {
		return captureConfiguredPlatformMetadata(ctx, ManagedRepositoriesDir, source, repository, id, header, offline.Recipient(), dump)
	}
	receipt, err := capture(generation, write)
	must(err)
	if receipt.Generation != generation || receipt.Repository != repository || receipt.DatabaseBytes != int64(len(payload)) {
		t.Fatalf("unexpected receipt: %+v", receipt)
	}
	interruption := errors.New("stop before publication")
	fail := func(w io.Writer) error {
		_, _ = io.WriteString(w, "PGDMP-partial")
		return interruption
	}
	if replay, err := capture(generation, fail); err != nil || replay != receipt {
		t.Fatalf("repeat did not reuse the original generation: %+v %v", replay, err)
	}
	if _, err := capture(interrupted, fail); !errors.Is(err, interruption) {
		t.Fatalf("expected interruption, got %v", err)
	}
	entries, err := os.ReadDir(share)
	must(err)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".partial-") || entry.Name() == filepath.Base(incomplete) {
			t.Fatalf("interrupted publication left %s", entry.Name())
		}
	}
	raw, err := os.ReadFile(bundle)
	must(err)
	if bytes.Contains(raw, payload) {
		t.Fatal("server received the unencrypted database")
	}

	work := t.TempDir()
	archive := filepath.Join(work, "recovered.age")
	if _, err := FetchMountedPlatformMetadata(ctx, repository, generation, strings.Repeat("0", 64), archive); !errors.Is(err, ErrPlatformMetadataIntegrity) {
		t.Fatalf("the trusted digest was ignored: %v", err)
	}
	if got, err := FetchMountedPlatformMetadata(ctx, repository, generation, receipt.SHA256, archive); err != nil || got != receipt {
		t.Fatalf("could not recover from the registered share: %+v %v", got, err)
	}
	staging := filepath.Join(work, "recovered")
	_, err = StagePlatformMetadata(ctx, archive, receipt.SHA256, staging, offline)
	must(err)
	dump, err := os.ReadFile(filepath.Join(staging, platformDatabaseFile))
	if err != nil || !bytes.Equal(dump, payload) {
		t.Fatalf("recovered a different database: %v", err)
	}
	if _, err := FetchMountedPlatformMetadata(ctx, repository, generation, receipt.SHA256, archive); !errors.Is(err, os.ErrExist) {
		t.Fatalf("already recovered archive was overwritten: %v", err)
	}
	raw[0] ^= 0x80
	must(os.WriteFile(bundle, raw, 0600))
	if _, err := FetchMountedPlatformMetadata(ctx, repository, generation, receipt.SHA256, filepath.Join(work, "damaged.age")); !errors.Is(err, ErrPlatformMetadataIntegrity) {
		t.Fatalf("accepted modified ciphertext: %v", err)
	}
	if _, err := capture(generation, write); !errors.Is(err, ErrPlatformMetadataIntegrity) {
		t.Fatalf("replaced a modified backup on retry: %v", err)
	}
	raw[len(raw)-1] ^= 0x80
	must(os.WriteFile(bundle, raw, 0600))
	if _, err := FetchMountedPlatformMetadata(ctx, repository, generation, receipt.SHA256, filepath.Join(work, "bad-footer.age")); !errors.Is(err, ErrPlatformMetadataIntegrity) {
		t.Fatalf("accepted a modified receipt trailer: %v", err)
	}
	t.Log("BBHYPER_METADATA_MOUNTED_RECOVERY_OK Verified encrypted recovery, interruption and integrity on the registered share")

	if script, binary := os.Getenv("BBHYPER_TEST_METADATA_TIMER"), os.Getenv("BBHYPER_TEST_METADATA_COMPUTE"); script != "" && binary != "" {
		out := runOffsiteTestCommand(t, ctx, "/bin/bash", script, binary, "--mounted", repository)
		if !bytes.Contains(out, []byte("BBHYPER_METADATA_TIMER_MOUNTED_OK")) {
			t.Fatalf("the actual metadata timer did not publish and fetch the mounted backup:\n%s", out)
		}
		matches, err := filepath.Glob(filepath.Join(share, "*"+mountedPlatformMetadataSuffix))
		must(err)
		if len(matches) != 2 {
			t.Fatalf("the scheduler did not publish exactly one new generation: %v", matches)
		}
		t.Log(string(out))
	}
}
