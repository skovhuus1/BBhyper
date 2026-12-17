package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

func TestNativeS3SiteExport(t *testing.T) {
	endpoint, ca := os.Getenv("BBHYPER_TEST_S3_ENDPOINT"), os.Getenv("BBHYPER_TEST_S3_CA")
	export := os.Getenv("BBHYPER_TEST_S3_EXPORT_DIR")
	offlineRecipient := os.Getenv("BBHYPER_TEST_S3_OFFLINE_RECIPIENT")
	if endpoint == "" || ca == "" || export == "" || offlineRecipient == "" || os.Geteuid() != 0 {
		t.Skip("requires an isolated TLS-enabled S3 server, a root test process and the public recovery recipient")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	work := t.TempDir()
	requireOffsiteTest(t, os.Chmod(work, 0700))
	profile := s3RepositoryProfile{ID: "ed115b8b-33ca-4c44-8a37-51f7fcb2b310", Name: "Offsite TLS fixture", Endpoint: endpoint,
		Bucket: "bbh-isolated-sites", Region: "us-east-1", Prefix: "test-site", CAFile: ca,
		CredentialsFile: filepath.Join(work, "s3-auth"), IdentityFile: filepath.Join(work, "node.age-key"), SpoolDirectory: work}
	credentials, err := json.Marshal(S3Credentials{AccessKey: os.Getenv("BBHYPER_TEST_S3_ACCESS_KEY"), SecretKey: os.Getenv("BBHYPER_TEST_S3_SECRET_KEY")})
	requireOffsiteTest(t, err)
	requireOffsiteTest(t, os.WriteFile(profile.CredentialsFile, credentials, 0600))
	_, err = GenerateOffsiteRecoveryKey(profile.IdentityFile)
	requireOffsiteTest(t, err)
	_, err = SetOffsiteRecoveryKeys(profile.IdentityFile, "", offlineRecipient)
	requireOffsiteTest(t, err)
	remote, err := connectS3Repository(ctx, profile)
	requireOffsiteTest(t, err)
	defer remote.close()
	_, err = remote.client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(profile.Bucket)})
	requireOffsiteTest(t, err)
	_, err = remote.client.PutBucketVersioning(ctx, &s3.PutBucketVersioningInput{Bucket: aws.String(profile.Bucket),
		VersioningConfiguration: &types.VersioningConfiguration{Status: types.BucketVersioningStatusEnabled}})
	requireOffsiteTest(t, err)
	registry := filepath.Join(work, "registry")
	withoutCA := profile
	withoutCA.CAFile = ""
	if _, err := configureS3Repository(ctx, registry, withoutCA, false); !errors.Is(err, ErrS3Repository) {
		t.Fatalf("accepted the remote service without its trusted TLS certificate: %v", err)
	}
	setup, err := configureS3Repository(ctx, registry, profile, true)
	requireOffsiteTest(t, err)
	if !setup.Ready || !setup.ProbeCleaned {
		t.Fatalf("S3 registration did not confirm communication and publication over TLS: %+v", setup)
	}
	source := ManagedRepository{ID: "9eb91ec6-dafd-43c9-84aa-1b9648f700e0", Name: "Source", Path: filepath.Join(work, "source")}
	requireOffsiteTest(t, os.Mkdir(source.Path, 0700))
	requireOffsiteTest(t, Initialize(source.Path))
	requireOffsiteTest(t, registerManagedRepository(registry, source))
	point := seedS3MultipartPoint(t, ctx, source.Path)
	input := VerificationRequest{RepositoryID: source.ID, PointID: point.Manifest.ID, ManifestSHA256: point.SHA256}
	_, err = copyManagedPoint(ctx, registry, CopyRequest{VerificationRequest: input, DestinationRepositoryID: profile.ID})
	requireOffsiteTest(t, err)
	name := offsiteObjectName(point.Manifest.ID)
	ref, err := remote.readArchiveRef(name)
	requireOffsiteTest(t, err)
	if ref.VersionID == "" || ref.VersionID == "null" {
		t.Fatal("the remote catalogue did not record an exact archive version")
	}
	stored, err := remote.getObject(remote.archiveKey(ref.ArchiveID), ref)
	requireOffsiteTest(t, err)
	defer stored.Close()
	archive, err := io.ReadAll(io.LimitReader(stored, 32<<20))
	requireOffsiteTest(t, err)
	if !bytes.HasPrefix(archive, []byte("age-encryption.org/v1\n")) || bytes.Contains(archive, []byte("s3-fixture")) ||
		bytes.Contains(archive, bytes.Repeat([]byte{0}, 512)) {
		t.Fatal("the remote service did not store only an encrypted archive")
	}
	requireOffsiteTest(t, os.WriteFile(filepath.Join(export, name), archive, 0600))
	proof := fmt.Sprintf("%s %s %s\n", point.Manifest.ID, point.SHA256, point.Manifest.Files[0].SHA256)
	requireOffsiteTest(t, os.WriteFile(filepath.Join(export, "expected"), []byte(proof), 0600))
	t.Log("BBHYPER_NATIVE_S3_REMOTE_TLS_EXPORT_OK")
}

func TestNativeLTFSFixture(t *testing.T) {
	work := os.Getenv("BBHYPER_TEST_LTFS_FIXTURE")
	if work == "" || os.Geteuid() != 0 {
		t.Skip("requires disposable virtual LTFS drive")
	}
	source := filepath.Join(work, "source")
	requireOffsiteTest(t, os.Mkdir(source, 0700))
	requireOffsiteTest(t, Initialize(source))
	point := seedS3MultipartPoint(t, t.Context(), source)
	proof := fmt.Sprintf("%s %s %s\n", point.Manifest.ID, point.SHA256, point.Manifest.Files[0].SHA256)
	requireOffsiteTest(t, os.WriteFile(filepath.Join(work, "expected"), []byte(proof), 0600))
}
