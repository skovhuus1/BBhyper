//go:build linux

package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestNativePlatformMetadataS3(t *testing.T) {
	endpoint, ca := os.Getenv("BBHYPER_TEST_S3_ENDPOINT"), os.Getenv("BBHYPER_TEST_S3_CA")
	if endpoint == "" || ca == "" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable Linux host with a TLS-enabled S3 server")
	}
	t.Run("conditional publication", func(t *testing.T) { testPlatformMetadataS3(t, endpoint, ca, false) })
	t.Run("object lock", func(t *testing.T) { testPlatformMetadataS3(t, endpoint, ca, true) })
}

func testPlatformMetadataS3(t *testing.T, endpoint, ca string, immutable bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		requireOffsiteTest(t, err)
	}
	work := t.TempDir()
	var nonce [8]byte
	rand.Read(nonce[:])
	profile := s3RepositoryProfile{
		ID: "19e48c3e-600f-4fda-8d58-1003bd8de5fa", Name: "Metadata fixture",
		Endpoint: endpoint, Bucket: "bbh-platform-" + hex.EncodeToString(nonce[:]), Region: "us-east-1",
		Prefix: "backup", CAFile: ca, CredentialsFile: filepath.Join(work, "credentials.json"),
		IdentityFile: filepath.Join(work, "repository.age-key"), SpoolDirectory: work,
	}
	if immutable {
		profile.ImmutableDays = 1
	}
	credentials, err := json.Marshal(S3Credentials{
		AccessKey: os.Getenv("BBHYPER_TEST_S3_ACCESS_KEY"), SecretKey: os.Getenv("BBHYPER_TEST_S3_SECRET_KEY"),
	})
	must(err)
	must(os.WriteFile(profile.CredentialsFile, credentials, 0600))
	_, err = GenerateOffsiteRecoveryKey(profile.IdentityFile)
	must(err)

	remote, err := connectS3Repository(ctx, profile)
	must(err)
	defer remote.close()
	_, err = remote.client.CreateBucket(ctx, &s3.CreateBucketInput{
		Bucket: aws.String(profile.Bucket), ObjectLockEnabledForBucket: aws.Bool(immutable),
	})
	must(err)
	sender, receiver := filepath.Join(work, "sender"), filepath.Join(work, "receiver")
	_, err = configureS3Repository(ctx, sender, profile, true)
	must(err)
	_, err = configureS3Repository(ctx, receiver, profile, true)
	must(err)

	source, header := platformMetadataTestRoot(t, true)
	offline, err := age.GenerateX25519Identity()
	must(err)
	dump := make([]byte, s3MinimumPartBytes+(1<<20))
	rand.Read(dump)
	copy(dump, "PGDMP")
	write := func(output io.Writer) error {
		_, err := output.Write(dump)
		return err
	}
	const generation = "000ba33d-d9ff-4fb9-8581-47925a2fc27f"
	const interrupted = "45b5eb29-0e22-4fe9-9e40-ea7caf3190c1"
	capture := func(id string, dump func(io.Writer) error) (RepositoryMetadataReceipt, error) {
		return captureS3PlatformMetadata(ctx, sender, source, profile.ID, id, header, offline.Recipient(), dump)
	}

	var receipt RepositoryMetadataReceipt
	if immutable {
		receipt, err = capture(generation, write)
		must(err)
	} else {
		var captures [2]RepositoryMetadataReceipt
		var results [2]error
		var writers sync.WaitGroup
		for i := range captures {
			writers.Go(func() { captures[i], results[i] = capture(generation, write) })
		}
		writers.Wait()
		for _, result := range results {
			must(result)
		}
		if captures[0] != captures[1] {
			t.Fatalf("concurrent writers accepted different generations: %+v", captures)
		}
		receipt = captures[0]
	}
	if receipt.Repository != profile.ID || receipt.Generation != generation || receipt.DatabaseBytes != int64(len(dump)) {
		t.Fatalf("invalid backup receipt: %+v", receipt)
	}
	index, err := remote.readPlatformMetadataIndex(generation, receipt.SHA256)
	must(err)
	if !strings.HasSuffix(strings.Trim(index.Archive.ETag, "\""), "-2") {
		t.Fatalf("the S3 fixture did not publish multipart ciphertext: %+v", index.Archive)
	}
	stopped := errors.New("stop mid-upload")
	fail := func(output io.Writer) error {
		if err := write(output); err != nil {
			return err
		}
		return stopped
	}
	if reused, err := capture(generation, fail); err != nil || reused != receipt {
		t.Fatalf("retry failed to verify the original generation: %+v %v", reused, err)
	}
	if _, err := capture(interrupted, fail); !errors.Is(err, stopped) {
		t.Fatalf("interrupted upload accepted: %v", err)
	}
	if _, err := remote.readPlatformMetadataIndex(interrupted, ""); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("interrupted backup published a generation: %v", err)
	}
	incomplete, err := remote.client.ListMultipartUploads(ctx, &s3.ListMultipartUploadsInput{
		Bucket: aws.String(profile.Bucket), Prefix: aws.String(remote.base + "archives/"),
	})
	must(err)
	if len(incomplete.Uploads) != 0 {
		t.Fatalf("interrupted capture left incomplete multipart uploads: %+v", incomplete.Uploads)
	}
	archives, err := remote.client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
		Bucket: aws.String(profile.Bucket), Prefix: aws.String(remote.base + "archives/"),
	})
	must(err)
	if len(archives.Contents) != 1 {
		t.Fatalf("concurrent or interrupted capture left extra archives: %+v", archives.Contents)
	}

	recovery := filepath.Join(work, "backup.age")
	fetch := func(digest, output string) (RepositoryMetadataReceipt, error) {
		return fetchS3PlatformMetadata(ctx, receiver, profile.ID, generation, digest, output)
	}
	if _, err := fetch(strings.Repeat("0", 64), recovery); !errors.Is(err, ErrPlatformMetadataIntegrity) {
		t.Fatalf("accepted a conflicting recovery checksum: %v", err)
	}
	key := remote.base + s3PlatformMetadataPrefix + generation
	if immutable {
		if index.RetainedUntil.IsZero() {
			t.Fatal("object lock was not applied")
		}
		if remote.removeS3Object(remote.archiveKey(index.Archive.ArchiveID), index.Archive.VersionID) {
			t.Fatal("the locked archive could be permanently deleted")
		}
		if !remote.removeS3Object(key, "") {
			t.Fatal("could not create the disposable delete marker")
		}
	}
	if recovered, err := fetch(receipt.SHA256, recovery); err != nil || recovered != receipt {
		t.Fatalf("failed to fetch the trusted generation: %+v %v", recovered, err)
	}
	staging := filepath.Join(work, "staged")
	_, err = StagePlatformMetadata(ctx, recovery, receipt.SHA256, staging, offline)
	must(err)
	restored, err := os.ReadFile(filepath.Join(staging, platformDatabaseFile))
	must(err)
	if !bytes.Equal(restored, dump) {
		t.Fatal("the decrypted database did not match the capture")
	}
	if _, err := fetch(receipt.SHA256, recovery); !errors.Is(err, os.ErrExist) {
		t.Fatalf("overwrote a previous recovery: %v", err)
	}
	if immutable {
		t.Log("BBHYPER_METADATA_S3_OBJECT_LOCK_OK Recovered a protected generation hidden by an S3 delete marker")
	} else {
		_, err := remote.client.PutObject(ctx, &s3.PutObjectInput{
			Bucket: aws.String(profile.Bucket), Key: aws.String(remote.archiveKey(index.Archive.ArchiveID)),
			Body: strings.NewReader("replaced data"),
		})
		must(err)
		if _, err := fetch(receipt.SHA256, filepath.Join(work, "damaged.age")); !errors.Is(err, ErrPlatformMetadataIntegrity) {
			t.Fatalf("fetched a replaced archive: %v", err)
		}
		t.Log("BBHYPER_METADATA_S3_RECOVERY_OK Verified multipart publication, concurrent retry, interruption and recovery")
	}

	if script, binary := os.Getenv("BBHYPER_TEST_METADATA_TIMER"), os.Getenv("BBHYPER_TEST_METADATA_COMPUTE"); immutable && script != "" && binary != "" {
		profile.ID = "7da544b0-b072-483c-a5c1-c456b5fb85c4"
		profile.Prefix += "/daily"
		raw, err := json.Marshal(profile)
		must(err)
		profileFile := filepath.Join(work, "timer.json")
		must(os.WriteFile(profileFile, raw, 0600))
		output := runOffsiteTestCommand(t, ctx, "/bin/bash", script, binary, "--s3", profileFile)
		if !bytes.Contains(output, []byte("BBHYPER_METADATA_TIMER_S3_OK")) {
			t.Fatalf("the real metadata timer did not publish and fetch the S3 backup:\n%s", output)
		}
		timerRemote, err := connectS3Repository(ctx, profile)
		must(err)
		defer timerRemote.close()
		list, err := timerRemote.client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
			Bucket: aws.String(profile.Bucket), Prefix: aws.String(timerRemote.base + s3PlatformMetadataPrefix),
		})
		must(err)
		if len(list.Contents) != 1 {
			t.Fatalf("the S3 timer published more than one generation: %+v", list.Contents)
		}
		t.Log("BBHYPER_METADATA_TIMER_S3_OK Real systemd timer published a protected S3 generation with a verified retry and fetch")
	}
}
