package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

func TestNativeImmutableS3Backup(t *testing.T) {
	endpoint, ca := os.Getenv("BBHYPER_TEST_S3_ENDPOINT"), os.Getenv("BBHYPER_TEST_S3_CA")
	if endpoint == "" || ca == "" || os.Geteuid() != 0 {
		t.Skip("requires an isolated, TLS-enabled S3 server and a root test process")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	work := t.TempDir()
	var nonce [8]byte
	rand.Read(nonce[:])
	profile := s3RepositoryProfile{ID: "ed115b8b-33ca-4c44-8a37-51f7fcb2b310", Name: "S3 Object Lock fixture", Endpoint: endpoint,
		Bucket: "bbh-lock-" + hex.EncodeToString(nonce[:]), Region: "us-east-1", Prefix: "test", CAFile: ca,
		CredentialsFile: filepath.Join(work, "credentials.json"), IdentityFile: filepath.Join(work, "identity.key"),
		SpoolDirectory: work, ImmutableDays: 1}
	credentials, err := json.Marshal(S3Credentials{AccessKey: os.Getenv("BBHYPER_TEST_S3_ACCESS_KEY"), SecretKey: os.Getenv("BBHYPER_TEST_S3_SECRET_KEY")})
	must(err)
	must(os.WriteFile(profile.CredentialsFile, credentials, 0600))
	_, err = GenerateOffsiteRecoveryKey(profile.IdentityFile)
	must(err)
	remote, err := connectS3Repository(ctx, profile)
	must(err)
	defer remote.close()
	bucket := aws.String(profile.Bucket)
	_, err = remote.client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: bucket, ObjectLockEnabledForBucket: aws.Bool(true)})
	must(err)
	config := filepath.Join(work, "registry")
	check, err := configureS3Repository(ctx, config, profile, true)
	must(err)
	if !check.Ready || check.ObjectLockEnabled == nil || !*check.ObjectLockEnabled {
		t.Fatalf("the test bucket did not enable object lock: %+v", check)
	}
	nonLockable := profile
	nonLockable.Bucket += "-plain"
	_, err = remote.client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(nonLockable.Bucket)})
	must(err)
	if _, err := configureS3Repository(ctx, filepath.Join(work, "plain-registry"), nonLockable, true); !errors.Is(err, ErrS3ObjectLock) {
		t.Fatalf("an unprotected bucket was accepted: %v", err)
	}

	source := ManagedRepository{ID: "9eb91ec6-dafd-43c9-84aa-1b9648f700e0", Name: "Source", Path: filepath.Join(work, "source")}
	output := ManagedRepository{ID: "41694531-c396-43d9-be22-da88fd31bc33", Name: "Restored", Path: filepath.Join(work, "restore")}
	for _, repository := range []ManagedRepository{source, output} {
		must(os.Mkdir(repository.Path, 0700))
		must(Initialize(repository.Path))
		must(registerManagedRepository(config, repository))
	}
	point := seedS3MultipartPoint(t, ctx, source.Path)
	input := CopyRequest{VerificationRequest: VerificationRequest{RepositoryID: source.ID, PointID: point.Manifest.ID,
		ManifestSHA256: point.SHA256}, DestinationRepositoryID: profile.ID}
	copied, err := copyManagedPoint(ctx, config, input)
	must(err)
	ref, until, err := remote.readImmutablePointer(offsiteObjectName(point.Manifest.ID), point.SHA256)
	must(err)
	if until.Before(time.Now().Add(23*time.Hour)) || !copied.ProtectedUntil.Equal(until) {
		t.Fatalf("confirmed deadline is too short: %v", until)
	}
	markerKey := remote.base + "repository"
	pointerKey := remote.base + "points/" + offsiteObjectName(point.Manifest.ID)
	markerVersion, err := remote.matchingMarkerVersion(markerKey, []byte(profile.ID+"\n"))
	must(err)
	pointers, err := remote.objectVersions(pointerKey)
	must(err)
	if len(pointers) != 1 {
		t.Fatalf("expected one recovery record, got %d", len(pointers))
	}
	objects := map[string]string{markerKey: markerVersion, pointerKey: pointers[0].VersionID, remote.archiveKey(ref.ArchiveID): ref.VersionID}
	for key, version := range objects {
		_, err := remote.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: bucket, Key: aws.String(key), VersionId: aws.String(version)})
		if code := s3ErrorCode(err); code != "AccessDenied" && code != "InvalidRequest" {
			t.Fatalf("deleting the retained version of %s was not rejected by Object Lock: %v", key, err)
		}
		_, err = remote.client.PutObjectRetention(ctx, &s3.PutObjectRetentionInput{Bucket: bucket, Key: aws.String(key), VersionId: aws.String(version),
			Retention: &types.ObjectLockRetention{Mode: types.ObjectLockRetentionModeCompliance, RetainUntilDate: aws.Time(time.Now().UTC().Add(time.Hour))}})
		if err == nil {
			t.Fatalf("the retained version of %s was allowed to expire sooner", key)
		}
		_, err = remote.client.PutObject(ctx, &s3.PutObjectInput{Bucket: bucket, Key: aws.String(key), Body: bytes.NewReader([]byte("replacement side version"))})
		must(err)
		_, err = remote.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: bucket, Key: aws.String(key)})
		must(err)
	}
	resumed, err := copyManagedPoint(ctx, config, input)
	must(err)
	if !resumed.Reused || !resumed.ProtectedUntil.Equal(until) {
		t.Fatal("resuming a hidden recovery point created a new copy")
	}
	verify := VerificationRequest{RepositoryID: profile.ID, PointID: point.Manifest.ID, ManifestSHA256: point.SHA256, Offsite: true}
	verified, err := verifyManagedPoint(ctx, config, verify)
	must(err)
	if !verified.ProtectedUntil.Equal(until) {
		t.Fatal("integrity verification did not confirm the retained archive dates")
	}
	verify.Offsite = false
	_, err = copyManagedPoint(ctx, config, CopyRequest{VerificationRequest: verify, DestinationRepositoryID: output.ID})
	must(err)
	restored, err := OpenRepository(output.Path)
	must(err)
	defer restored.Close()
	copy, err := restored.OpenPoint(point.Manifest.ID)
	must(err)
	defer copy.Close()
	if copy.SHA256 != point.SHA256 {
		t.Fatal("recovery returned a replaced manifest")
	}
	must(copy.Verify(ctx))
}
