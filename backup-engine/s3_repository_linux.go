package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"golang.org/x/sys/unix"
)

const s3ProfileSuffix = ".s3.json"
const s3Namespace = ".bbhyper-s3-v1/"

var ErrS3Repository = errors.New("the S3 backup repository is unavailable or has a different identity")

type s3RepositoryProfile struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Endpoint        string `json:"endpoint"`
	Bucket          string `json:"bucket"`
	Region          string `json:"region"`
	Prefix          string `json:"prefix,omitempty"`
	CredentialsFile string `json:"credentialsFile"`
	IdentityFile    string `json:"identityFile"`
	CAFile          string `json:"caFile,omitempty"`
	SpoolDirectory  string `json:"spoolDirectory,omitempty"`
	AllowHTTP       bool   `json:"allowHttp,omitempty"`
}

func (p s3RepositoryProfile) valid() bool {
	return ValidID(p.ID) && validRepositoryName(p.Name) && validS3Location(p.Endpoint, p.Bucket, p.Region, p.Prefix, p.AllowHTTP) &&
		validConfigPath(p.CredentialsFile) && validConfigPath(p.IdentityFile) &&
		(p.CAFile == "" || validConfigPath(p.CAFile)) && (p.SpoolDirectory == "" || validConfigPath(p.SpoolDirectory))
}

func readS3Profile(data []byte) (s3RepositoryProfile, error) {
	var profile s3RepositoryProfile
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&profile) != nil || decoder.Decode(new(any)) != io.EOF || !profile.valid() {
		return profile, ErrS3Repository
	}
	return profile, nil
}

func loadS3Profile(root *os.Root, id string) (s3RepositoryProfile, error) {
	if !ValidID(id) {
		return s3RepositoryProfile{}, ErrS3Repository
	}
	data, err := readMetadata(root, id+s3ProfileSuffix, 24<<10)
	if err != nil {
		return s3RepositoryProfile{}, err
	}
	profile, err := readS3Profile(data)
	if err != nil || profile.ID != id {
		return s3RepositoryProfile{}, ErrS3Repository
	}
	return profile, nil
}

func readS3Credentials(filename string) (aws.Credentials, error) {
	data, err := readPrivateConfig(filename, 12<<10)
	if err != nil {
		return aws.Credentials{}, fmt.Errorf("read private S3 credentials: %w", err)
	}
	defer clear(data)
	var values S3Credentials
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&values) != nil || decoder.Decode(new(any)) != io.EOF || !values.valid() {
		return aws.Credentials{}, errors.New("invalid private S3 credentials")
	}
	return s3AWSCredentials(values), nil
}

func s3AWSCredentials(values S3Credentials) aws.Credentials {
	return aws.Credentials{AccessKeyID: values.AccessKey, SecretAccessKey: values.SecretKey, SessionToken: values.SessionToken, Source: "BBHyper"}
}

type s3Repository struct {
	ctx       context.Context
	client    *s3.Client
	transport *http.Transport
	profile   s3RepositoryProfile
	base      string
	identity  *age.X25519Identity
	staging   *s3ArchiveRef
}

func connectS3Repository(ctx context.Context, profile s3RepositoryProfile) (*s3Repository, error) {
	identity, err := readOffsiteIdentity(profile.IdentityFile)
	if err != nil {
		return nil, err
	}
	credentials, err := readS3Credentials(profile.CredentialsFile)
	if err != nil {
		return nil, err
	}
	var pem []byte
	if profile.CAFile != "" {
		pem, err = readPrivateConfig(profile.CAFile, 128<<10)
		if err != nil {
			return nil, fmt.Errorf("read S3 certificate authority: %w", err)
		}
		if len(pem) == 0 {
			return nil, errors.New("invalid S3 certificate authority")
		}
	}
	remote, err := newS3Repository(ctx, profile, credentials, pem)
	if err != nil {
		return nil, err
	}
	remote.identity = identity
	return remote, nil
}

func newS3Repository(ctx context.Context, profile s3RepositoryProfile, credentials aws.Credentials, pem []byte) (*s3Repository, error) {
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if len(pem) != 0 {
		tlsConfig.RootCAs = x509.NewCertPool()
		if !tlsConfig.RootCAs.AppendCertsFromPEM(pem) {
			return nil, errors.New("invalid S3 certificate authority")
		}
	}
	transport := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:       tlsConfig,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: time.Minute,
		IdleConnTimeout:       60 * time.Second,
		MaxIdleConnsPerHost:   4,
	}
	client := s3.New(s3.Options{
		Region: profile.Region, BaseEndpoint: aws.String(strings.TrimSuffix(profile.Endpoint, "/")), UsePathStyle: true,
		Credentials:                aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) { return credentials, nil }),
		HTTPClient:                 &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
	})
	base := s3Namespace
	if profile.Prefix != "" {
		base = profile.Prefix + "/" + base
	}
	return &s3Repository{ctx: ctx, client: client, transport: transport, profile: profile, base: base}, nil
}

func (r *s3Repository) close() { r.transport.CloseIdleConnections() }

func (r *s3Repository) recipient() age.Recipient { return r.identity.Recipient() }

func TestS3Connection(ctx context.Context, input S3ConnectionRequest) (S3RepositoryCheck, error) {
	if !input.Valid() {
		return S3RepositoryCheck{}, ErrS3Repository
	}
	work, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	profile := s3RepositoryProfile{ID: input.RepositoryID, Endpoint: input.Endpoint, Bucket: input.Bucket,
		Region: input.Region, Prefix: input.Prefix}
	remote, err := newS3Repository(work, profile, s3AWSCredentials(input.S3Credentials), []byte(input.CertificateAuthority))
	if err != nil {
		return S3RepositoryCheck{}, err
	}
	defer remote.close()
	return remote.testConnection()
}

func ConfigureManagedS3Repository(ctx context.Context, filename string, register bool) (S3RepositoryCheck, error) {
	data, err := readPrivateConfig(filename, 24<<10)
	if err != nil {
		return S3RepositoryCheck{}, err
	}
	profile, err := readS3Profile(data)
	if err != nil {
		return S3RepositoryCheck{}, err
	}
	return configureS3Repository(ctx, ManagedRepositoriesDir, profile, register)
}

func configureS3Repository(ctx context.Context, config string, profile s3RepositoryProfile, register bool) (S3RepositoryCheck, error) {
	work, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	remote, err := connectS3Repository(work, profile)
	if err != nil {
		return S3RepositoryCheck{}, err
	}
	defer remote.close()
	if !register {
		return remote.testConnection()
	}
	return registerS3Repository(config, profile, remote, nil)
}

func registerS3Repository(config string, profile s3RepositoryProfile, remote *s3Repository, saveSecrets func(*Repository) error) (S3RepositoryCheck, error) {
	if err := os.MkdirAll(config, 0700); err != nil {
		return S3RepositoryCheck{}, err
	}
	registry, err := openDirectory(config)
	if err != nil {
		return S3RepositoryCheck{}, err
	}
	defer registry.Close()
	if err := unix.Flock(int(registry.dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return S3RepositoryCheck{}, err
	}
	if err := checkRepositoryIDAvailable(registry.root, profile.ID, s3ProfileSuffix); err != nil {
		return S3RepositoryCheck{}, err
	}
	previous, err := loadS3Profile(registry.root, profile.ID)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return S3RepositoryCheck{}, err
	}
	if err == nil && previous != profile {
		return S3RepositoryCheck{}, ErrManagedRepository
	}
	check, err := remote.testConnection()
	if err != nil {
		return check, err
	}
	if err := remote.checkMarker(true); err != nil {
		return check, err
	}
	if saveSecrets != nil {
		if err := saveSecrets(registry); err != nil {
			return S3RepositoryCheck{}, err
		}
	}
	data, err := json.Marshal(profile)
	if err != nil {
		return check, err
	}
	return check, publishMatchingMetadata(registry, profile.ID+s3ProfileSuffix, data)
}

func (r *s3Repository) testConnection() (S3RepositoryCheck, error) {
	var result S3RepositoryCheck
	if err := r.checkDestination(); err != nil {
		return result, err
	}
	if err := r.checkMarker(false); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return result, err
		}
		if err := r.ensureEmptyRepositoryData(); err != nil {
			return result, err
		}
	}
	var nonce [16]byte
	rand.Read(nonce[:])
	key := r.base + "probes/" + hex.EncodeToString(nonce[:])
	data := []byte(fmt.Sprintf("BBHyper S3 publication probe %x\n", nonce))
	ref, err := r.putSmall(key, data)
	if err != nil {
		return result, err
	}
	defer func() {
		if !result.ProbeCleaned {
			r.removeS3Object(key, ref.VersionID)
		}
	}()
	if _, err := r.putSmall(key, []byte("must not replace")); !errors.Is(err, os.ErrExist) {
		return result, fmt.Errorf("%w: conditional publication failed", ErrS3Repository)
	}
	got, err := r.readSmall(key, ref, int64(len(data)))
	if err != nil || !bytes.Equal(got, data) {
		return result, fmt.Errorf("%w: verify publication probe", ErrS3Repository)
	}
	result.Ready = true
	result.ProbeCleaned = r.removeS3Object(key, ref.VersionID)
	lock, err := r.client.GetObjectLockConfiguration(r.ctx, &s3.GetObjectLockConfigurationInput{Bucket: aws.String(r.profile.Bucket)})
	if err == nil && lock.ObjectLockConfiguration != nil {
		enabled := lock.ObjectLockConfiguration.ObjectLockEnabled == types.ObjectLockEnabledEnabled
		result.ObjectLockEnabled = &enabled
	} else if s3ErrorCode(err) == "ObjectLockConfigurationNotFoundError" {
		enabled := false
		result.ObjectLockEnabled = &enabled
	}
	return result, nil
}

func s3ErrorCode(err error) string {
	var api smithy.APIError
	if errors.As(err, &api) {
		return api.ErrorCode()
	}
	return ""
}

func s3OperationError(operation string, err error) error {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var response *smithyhttp.ResponseError
	if errors.As(err, &response) {
		return fmt.Errorf("%w: %s returned HTTP %d", ErrS3Repository, operation, response.HTTPStatusCode())
	}
	return fmt.Errorf("%w: %s failed", ErrS3Repository, operation)
}
