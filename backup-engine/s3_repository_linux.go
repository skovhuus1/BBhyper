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
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"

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

var (
	ErrS3Repository = errors.New("the S3 backup repository is unavailable or has a different identity")
	s3BucketPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	s3RegionPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
)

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
	endpoint, err := url.Parse(p.Endpoint)
	if err != nil || len(p.Endpoint) > 1024 || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Opaque != "" ||
		endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" || strings.Contains(p.Endpoint, "#") ||
		(endpoint.EscapedPath() != "" && endpoint.EscapedPath() != "/") ||
		(endpoint.Scheme != "https" && !(p.AllowHTTP && endpoint.Scheme == "http")) {
		return false
	}
	return ValidID(p.ID) && validRepositoryName(p.Name) && s3BucketPattern.MatchString(p.Bucket) &&
		net.ParseIP(p.Bucket) == nil && !strings.Contains(p.Bucket, "..") && s3RegionPattern.MatchString(p.Region) &&
		validS3Prefix(p.Prefix) && validConfigPath(p.CredentialsFile) && validConfigPath(p.IdentityFile) &&
		(p.CAFile == "" || validConfigPath(p.CAFile)) && (p.SpoolDirectory == "" || validConfigPath(p.SpoolDirectory))
}

func validS3Prefix(prefix string) bool {
	return prefix == "" || (len(prefix) <= 512 && prefix != "." && fs.ValidPath(prefix) &&
		!strings.Contains(prefix, `\`) && strings.IndexFunc(prefix, unicode.IsControl) < 0)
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
	var values struct {
		AccessKey    string `json:"accessKey"`
		SecretKey    string `json:"secretKey"`
		SessionToken string `json:"sessionToken,omitempty"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&values) != nil || decoder.Decode(new(any)) != io.EOF || values.AccessKey == "" || len(values.AccessKey) > 128 ||
		values.SecretKey == "" || len(values.SecretKey) > 512 || len(values.SessionToken) > 8192 {
		return aws.Credentials{}, errors.New("invalid private S3 credentials")
	}
	for _, value := range []string{values.AccessKey, values.SecretKey, values.SessionToken} {
		if strings.IndexFunc(value, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
			return aws.Credentials{}, errors.New("invalid private S3 credentials")
		}
	}
	return aws.Credentials{AccessKeyID: values.AccessKey, SecretAccessKey: values.SecretKey, SessionToken: values.SessionToken, Source: "BBHyper"}, nil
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
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if profile.CAFile != "" {
		pem, err := readPrivateConfig(profile.CAFile, 128<<10)
		if err != nil {
			return nil, fmt.Errorf("read S3 certificate authority: %w", err)
		}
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
	return &s3Repository{ctx: ctx, client: client, transport: transport, profile: profile, base: base, identity: identity}, nil
}

func (r *s3Repository) close() { r.transport.CloseIdleConnections() }

func (r *s3Repository) recipient() age.Recipient { return r.identity.Recipient() }

type S3RepositoryCheck struct {
	Ready             bool  `json:"ready"`
	ObjectLockEnabled *bool `json:"objectLockEnabled,omitempty"`
	ProbeCleaned      bool  `json:"probeCleaned"`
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
