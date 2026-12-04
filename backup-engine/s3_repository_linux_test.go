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
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

func TestS3ProfileChecksEndpoint(t *testing.T) {
	profile := s3RepositoryProfile{ID: "ed115b8b-33ca-4c44-8a37-51f7fcb2b310", Name: "S3 fixture", Endpoint: "https://minio.example:9000",
		Bucket: "bbh-backups", Region: "us-east-1", Prefix: "office/backups", CredentialsFile: "/etc/bbh/s3.json", IdentityFile: "/etc/bbh/recovery.key"}
	if !profile.valid() {
		t.Fatal("valid S3 profile rejected")
	}
	for _, endpoint := range []string{"http://minio.example:9000", "https://user:pass@minio.example", "https://minio.example/key",
		"https://minio.example/?token=one", "https://minio.example/#", "file:///etc/passwd", "https://"} {
		t.Run(endpoint, func(t *testing.T) {
			invalid := profile
			invalid.Endpoint = endpoint
			if invalid.valid() {
				t.Fatal("invalid endpoint accepted")
			}
		})
	}
	profile.Endpoint, profile.AllowHTTP = "http://minio.example:9000", true
	if !profile.valid() {
		t.Fatal("explicit HTTP was rejected")
	}
	profile.Prefix = "tenant/../other"
	if profile.valid() {
		t.Fatal("a traversal segment in the backup prefix was accepted")
	}
}

func TestNativeManagedS3Backup(t *testing.T) {
	endpoint, ca := os.Getenv("BBHYPER_TEST_S3_ENDPOINT"), os.Getenv("BBHYPER_TEST_S3_CA")
	if endpoint == "" || ca == "" || os.Geteuid() != 0 {
		t.Skip("requires an isolated, TLS-enabled S3 server and a root test process")
	}
	t.Run("versioned", func(t *testing.T) { testManagedS3Backup(t, endpoint, ca, true) })
	t.Run("unversioned", func(t *testing.T) { testManagedS3Backup(t, endpoint, ca, false) })
}

func testManagedS3Backup(t *testing.T, endpoint, ca string, versioned bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	var bucketNonce [8]byte
	rand.Read(bucketNonce[:])
	profile := s3RepositoryProfile{ID: "ed115b8b-33ca-4c44-8a37-51f7fcb2b310", Name: "S3 fixture", Endpoint: endpoint,
		Bucket: "bbh-s3-" + hex.EncodeToString(bucketNonce[:]), Region: "us-east-1", Prefix: "office/backups", CAFile: ca,
		CredentialsFile: filepath.Join(root, "credentials.json"), IdentityFile: filepath.Join(root, "identity.key"), SpoolDirectory: root}
	credentials, err := json.Marshal(map[string]string{"accessKey": os.Getenv("BBHYPER_TEST_S3_ACCESS_KEY"), "secretKey": os.Getenv("BBHYPER_TEST_S3_SECRET_KEY")})
	must(err)
	must(os.WriteFile(profile.CredentialsFile, credentials, 0600))
	_, err = GenerateOffsiteRecoveryKey(profile.IdentityFile)
	must(err)
	remote, err := connectS3Repository(ctx, profile)
	must(err)
	defer remote.close()
	_, err = remote.client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(profile.Bucket)})
	must(s3OperationError("create disposable test bucket", err))
	if versioned {
		_, err = remote.client.PutBucketVersioning(ctx, &s3.PutBucketVersioningInput{Bucket: aws.String(profile.Bucket),
			VersioningConfiguration: &types.VersioningConfiguration{Status: types.BucketVersioningStatusEnabled}})
		must(s3OperationError("version the disposable test bucket", err))
	}
	pem, err := os.ReadFile(ca)
	must(err)
	connection := S3ConnectionRequest{
		RepositoryID: profile.ID, Endpoint: profile.Endpoint, Bucket: profile.Bucket, Region: profile.Region, Prefix: profile.Prefix,
		CertificateAuthority: string(pem), S3Credentials: S3Credentials{AccessKey: os.Getenv("BBHYPER_TEST_S3_ACCESS_KEY"),
			SecretKey: os.Getenv("BBHYPER_TEST_S3_SECRET_KEY")},
	}
	verifiedConnection, err := TestS3Connection(ctx, connection)
	must(err)
	if !verifiedConnection.Ready || !verifiedConnection.ProbeCleaned {
		t.Fatalf("the in-memory connection test failed: %+v", verifiedConnection)
	}
	if versioned {
		connection.RepositoryID = "524defb5-b185-4aa9-819b-62945fc80451"
		connection.Prefix += "/setup"
		identity, err := os.ReadFile(profile.IdentityFile)
		must(err)
		checkS3RepositoryRegistration(t, ctx, filepath.Join(root, "setup"), connection, string(identity))
	}
	config := filepath.Join(root, "registry")
	check, err := configureS3Repository(ctx, config, profile, false)
	must(err)
	if !check.Ready || !check.ProbeCleaned {
		t.Fatalf("test connection did not prove conditional publication: %+v", check)
	}
	if _, err := os.Stat(config); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("test connection registered its profile: %v", err)
	}
	check, err = configureS3Repository(ctx, config, profile, true)
	must(err)
	if !check.Ready || !check.ProbeCleaned {
		t.Fatalf("registration did not verify the remote repository: %+v", check)
	}
	must(remote.checkMarker(false))
	foreign := profile
	foreign.ID = "78606970-54e6-412a-93c0-3de57a27e243"
	if _, err := configureS3Repository(ctx, config, foreign, true); !errors.Is(err, ErrS3Repository) {
		t.Fatalf("a foreign ID took over the repository: %v", err)
	}

	source, destination := "9eb91ec6-dafd-43c9-84aa-1b9648f700e0", "41694531-c396-43d9-be22-da88fd31bc33"
	for _, item := range []ManagedRepository{
		{ID: source, Name: "Source", Path: filepath.Join(root, "source")},
		{ID: destination, Name: "Destination", Path: filepath.Join(root, "destination")},
	} {
		must(os.Mkdir(item.Path, 0700))
		must(Initialize(item.Path))
		must(registerManagedRepository(config, item))
	}
	point := seedS3MultipartPoint(t, ctx, filepath.Join(root, "source"))
	catalog, err := readManagedCatalog(ctx, config, CatalogQuery{})
	must(err)
	if !catalog.Valid(CatalogQuery{}) || len(catalog.Repositories) != 3 || catalog.Repositories[1].Kind != "s3" {
		t.Fatalf("unexpected registered S3 catalog: %+v", catalog)
	}
	local := VerificationRequest{RepositoryID: source, PointID: point.Manifest.ID, ManifestSHA256: point.SHA256}
	input := CopyRequest{VerificationRequest: local, DestinationRepositoryID: profile.ID}
	type result struct {
		receipt CopyReceipt
		err     error
	}
	results := make([]result, 2)
	var writers sync.WaitGroup
	for i := range results {
		writers.Go(func() { results[i].receipt, results[i].err = copyManagedPoint(ctx, config, input) })
	}
	writers.Wait()
	for _, result := range results {
		must(result.err)
		if result.receipt.CopyRequest != input || result.receipt.StoredBytes != point.Manifest.StoredBytes() {
			t.Fatalf("unexpected round-trip copy result: %+v", result.receipt)
		}
	}
	if results[0].receipt.Reused == results[1].receipt.Reused {
		t.Fatalf("expected a single new S3 backup: %+v", results)
	}
	ref, err := remote.readArchiveRef(offsiteObjectName(point.Manifest.ID))
	must(err)
	if (ref.VersionID != "" && ref.VersionID != "null") != versioned || !strings.HasSuffix(strings.Trim(ref.ETag, `"`), "-2") {
		t.Fatalf("unexpected S3 archive version or multipart receipt: %+v", ref)
	}
	checked := VerificationRequest{RepositoryID: profile.ID, PointID: point.Manifest.ID, ManifestSHA256: point.SHA256, Offsite: true}
	verify, err := verifyManagedPoint(ctx, config, checked)
	must(err)
	if verify.VerificationRequest != checked {
		t.Fatalf("the integrity receipt points to another backup: %+v", verify)
	}
	checked.Offsite = false
	_, err = copyManagedPoint(ctx, config, CopyRequest{VerificationRequest: checked, DestinationRepositoryID: destination})
	must(err)
	restored, err := OpenRepository(filepath.Join(root, "destination"))
	must(err)
	defer restored.Close()
	copy, err := restored.OpenPoint(point.Manifest.ID)
	must(err)
	defer copy.Close()
	if !reflect.DeepEqual(copy.RecoveryPoint, point) {
		t.Fatalf("S3 restore changed the manifest: %+v", copy.RecoveryPoint)
	}
	must(copy.Verify(ctx))

	// An unrelated latest version cannot replace the verified version in a pointer.
	key := remote.archiveKey(ref.ArchiveID)
	_, err = remote.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(profile.Bucket), Key: aws.String(key), Body: bytes.NewReader([]byte("damaged test version")),
	})
	must(err)
	checked.Offsite = true
	if versioned {
		_, err = verifyManagedPoint(ctx, config, checked)
		must(err)
		if !remote.removeS3Object(key, ref.VersionID) {
			t.Fatal("could not remove the archive version in the disposable test bucket")
		}
	}
	if _, err := verifyManagedPoint(ctx, config, checked); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("a replacement archive was substituted for the verified one: %v", err)
	}
	interrupted := errors.New("fixture ends during the multipart upload")
	if _, err := remote.uploadArchive("07070707070707070707070707070707", 32<<20, func(output io.Writer) error {
		if _, err := io.Copy(output, bytes.NewReader(make([]byte, s3MinimumPartBytes+512))); err != nil {
			return err
		}
		return interrupted
	}); !errors.Is(err, interrupted) {
		t.Fatalf("interrupted multipart test returned %v", err)
	}
	remaining, err := remote.client.ListMultipartUploads(ctx, &s3.ListMultipartUploadsInput{
		Bucket: aws.String(profile.Bucket), Prefix: aws.String(remote.base + "archives/"),
	})
	must(err)
	if len(remaining.Uploads) != 0 {
		t.Fatalf("interrupted upload left staged parts: %+v", remaining.Uploads)
	}
	if versioned && os.Getenv("BBHYPER_TEST_S3_INSTALLED") == "1" {
		t.Run("installed", func(t *testing.T) {
			checkInstalledS3Commands(t, profile, source, filepath.Join(root, "source"), point)
		})
	}
}

func checkS3RepositoryRegistration(t *testing.T, ctx context.Context, config string, connection S3ConnectionRequest, identity string) {
	t.Helper()
	input := S3RegistrationRequest{S3ConnectionRequest: connection, Name: "Browser setup", RecoveryIdentity: identity}
	for i := 0; i < 2; i++ {
		result, err := registerS3RepositoryFromRequest(ctx, config, input)
		if err != nil || !result.Ready || !result.ProbeCleaned {
			t.Fatalf("registered connection attempt %d failed: %+v, %v", i, result, err)
		}
	}
	root, err := os.OpenRoot(config)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	profile, err := loadS3Profile(root, connection.RepositoryID)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{profile.CredentialsFile, profile.IdentityFile, profile.CAFile} {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0600 || filepath.Dir(path) != config {
			t.Fatalf("registered material is outside the private registry or has the wrong permissions: %v", err)
		}
	}
	newConnection, err := connectS3Repository(ctx, profile)
	if err != nil {
		t.Fatal(err)
	}
	defer newConnection.close()
	if err := newConnection.checkMarker(false); err != nil {
		t.Fatal(err)
	}
	input.Name = "Different repository"
	if _, err := registerS3RepositoryFromRequest(ctx, config, input); !errors.Is(err, ErrManagedRepository) {
		t.Fatalf("registration overwrote an existing profile: %v", err)
	}
}

func checkInstalledS3Commands(t *testing.T, profile s3RepositoryProfile, source, sourcePath string, point RecoveryPoint) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Second)
	defer cancel()
	work := t.TempDir()
	compute := "/usr/lib/bbhyper/bbhyper-compute"
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	run := func(command string, arguments ...string) []byte {
		t.Helper()
		output, err := exec.CommandContext(ctx, command, arguments...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v: %s", command, arguments, err, output)
		}
		return output
	}
	write := func(path string, value any) {
		t.Helper()
		data, err := json.Marshal(value)
		must(err)
		must(os.WriteFile(path, data, 0600))
	}
	profile.ID = "01a304de-adaa-4424-a1fd-151ad2b44153"
	profile.Prefix += "/installed"
	profile.SpoolDirectory = ""
	config := filepath.Join(work, "repository.json")
	write(config, profile)
	var check S3RepositoryCheck
	must(json.Unmarshal(run(compute, "backup", "s3-test", "--file", config), &check))
	if !check.Ready || !check.ProbeCleaned {
		t.Fatalf("installed connection test failed: %+v", check)
	}
	run(compute, "backup", "s3-register", "--file", config)
	t.Cleanup(func() { _ = os.Remove(filepath.Join(ManagedRepositoriesDir, profile.ID+s3ProfileSuffix)) })

	target := "da8b70f8-fde0-4632-8035-8a5fb8027f2e"
	targetPath := filepath.Join(work, "recovered")
	must(os.Mkdir(targetPath, 0700))
	must(Initialize(targetPath))
	for _, repository := range []ManagedRepository{{ID: source, Name: "Installed source", Path: sourcePath},
		{ID: target, Name: "Installed target", Path: targetPath}} {
		run(compute, "backup", "register", "--id", repository.ID, "--name", repository.Name, "--repository", repository.Path)
		t.Cleanup(func() { _ = os.Remove(filepath.Join(ManagedRepositoriesDir, repository.ID+".json")) })
	}

	var nonce [16]byte
	_, err := rand.Read(nonce[:])
	must(err)
	id := hex.EncodeToString(nonce[:])
	id = id[:8] + "-" + id[8:12] + "-" + id[12:16] + "-" + id[16:20] + "-" + id[20:]
	job := func(directory, unit string, request, status any) {
		t.Helper()
		journal := filepath.Join("/etc/bbhyper/vms", directory, id)
		must(os.MkdirAll(journal, 0700))
		t.Cleanup(func() { _ = os.RemoveAll(journal) })
		write(filepath.Join(journal, "request.json"), request)
		run("/usr/bin/systemctl", "start", unit+"@"+id+".service")
		data, err := os.ReadFile(filepath.Join(journal, "result.json"))
		must(err)
		must(json.Unmarshal(data, status))
	}
	input := CopyRequest{VerificationRequest: VerificationRequest{
		RepositoryID: source, PointID: point.Manifest.ID, ManifestSHA256: point.SHA256,
	}, DestinationRepositoryID: profile.ID}
	var uploaded CopyStatus
	job(".backup-copies", "bbhyper-backup-copy-remote", input, &uploaded)
	if !uploaded.Valid(input) || uploaded.State != "completed" || uploaded.Receipt.Reused {
		t.Fatalf("installed copy job did not publish the backup: %+v", uploaded)
	}
	verification := VerificationRequest{RepositoryID: profile.ID, PointID: point.Manifest.ID, ManifestSHA256: point.SHA256, Offsite: true}
	var verified VerificationStatus
	job(".backup-verifications", "bbhyper-backup-verify-offsite", verification, &verified)
	if !verified.Valid(verification) || verified.State != "completed" {
		t.Fatalf("installed verification job did not confirm the remote backup: %+v", verified)
	}
	var receipt CopyReceipt
	must(json.Unmarshal(run(compute, "backup", "copy", "--source-id", profile.ID, "--destination-id", target,
		"--id", point.Manifest.ID, "--expect-manifest", point.SHA256), &receipt))
	if receipt.Reused || receipt.ManifestSHA256 != point.SHA256 || receipt.Files != verified.Receipt.Files {
		t.Fatalf("the installed recovery command returned a different backup: %+v", receipt)
	}
	run(compute, "backup", "verify", "--repository", targetPath, "--id", point.Manifest.ID, "--expect-manifest", point.SHA256)
}

func seedS3MultipartPoint(t *testing.T, ctx context.Context, path string) RecoveryPoint {
	t.Helper()
	repo, err := OpenRepository(path)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	id := "63bec87f-c2c0-40be-b9db-352192b8c81a"
	stage, err := repo.Begin(id)
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()
	const size = 20 << 20
	file, err := stage.Root().OpenFile(DiskName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(file.Truncate(size), file.Close()); err != nil {
		t.Fatal(err)
	}
	entry, err := stage.Fingerprint(ctx, DiskName)
	if err != nil {
		t.Fatal(err)
	}
	point, err := stage.Seal(Manifest{ID: id, VMID: "d7e5d7fd-54bf-4f97-bf43-cea90dc07733", Version: Version,
		CreatedAt: time.Now().UTC(), Definition: json.RawMessage(`{"name":"s3-fixture"}`), VirtualBytes: size, Files: []File{entry}})
	if err != nil {
		t.Fatal(err)
	}
	if err := stage.Publish(); err != nil {
		t.Fatal(err)
	}
	return point
}
