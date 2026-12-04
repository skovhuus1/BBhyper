package backup

import (
	"errors"
	"io/fs"
	"net"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

const S3ConnectionRequestLimit = 192 << 10

var (
	ErrS3ObjectLock = errors.New("the S3 repository could not confirm COMPLIANCE retention for the exact object versions")
	s3BucketPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	s3RegionPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
)

type S3ConnectionRequest struct {
	RepositoryID         string `json:"repositoryId"`
	Endpoint             string `json:"endpoint"`
	Bucket               string `json:"bucket"`
	Region               string `json:"region"`
	Prefix               string `json:"prefix,omitempty"`
	CertificateAuthority string `json:"certificateAuthority,omitempty"`
	ImmutableDays        uint16 `json:"immutableDays,omitempty"`
	S3Credentials
}

type S3Credentials struct {
	AccessKey    string `json:"accessKey"`
	SecretKey    string `json:"secretKey"`
	SessionToken string `json:"sessionToken,omitempty"`
}

type S3RegistrationRequest struct {
	S3ConnectionRequest
	Name             string `json:"name"`
	RecoveryIdentity string `json:"recoveryIdentity"`
}

func (request S3RegistrationRequest) Valid() bool {
	return request.S3ConnectionRequest.Valid() && validRepositoryName(request.Name) &&
		len(request.RecoveryIdentity) > 0 && len(request.RecoveryIdentity) <= 1024
}

func (request *S3RegistrationRequest) Clear() {
	request.S3ConnectionRequest.Clear()
	request.RecoveryIdentity = ""
}

func (request S3ConnectionRequest) Valid() bool {
	return ValidID(request.RepositoryID) && validS3Location(request.Endpoint, request.Bucket, request.Region, request.Prefix, false) &&
		len(request.CertificateAuthority) <= 64<<10 && request.ImmutableDays <= maxS3ImmutableDays && request.S3Credentials.valid()
}

const maxS3ImmutableDays = 3650

func (request *S3ConnectionRequest) Clear() { request.S3Credentials = S3Credentials{} }

func (credentials S3Credentials) valid() bool {
	if credentials.AccessKey == "" || len(credentials.AccessKey) > 128 || credentials.SecretKey == "" ||
		len(credentials.SecretKey) > 512 || len(credentials.SessionToken) > 8192 {
		return false
	}
	for _, value := range []string{credentials.AccessKey, credentials.SecretKey, credentials.SessionToken} {
		if strings.IndexFunc(value, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
			return false
		}
	}
	return true
}

func validS3Location(address, bucket, region, prefix string, allowHTTP bool) bool {
	endpoint, err := url.Parse(address)
	if err != nil || len(address) > 1024 || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Opaque != "" ||
		endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" || strings.Contains(address, "#") ||
		(endpoint.EscapedPath() != "" && endpoint.EscapedPath() != "/") ||
		(endpoint.Scheme != "https" && !(allowHTTP && endpoint.Scheme == "http")) {
		return false
	}
	return s3BucketPattern.MatchString(bucket) && net.ParseIP(bucket) == nil && !strings.Contains(bucket, "..") &&
		s3RegionPattern.MatchString(region) && validS3Prefix(prefix)
}

func validS3Prefix(prefix string) bool {
	return prefix == "" || (len(prefix) <= 512 && prefix != "." && fs.ValidPath(prefix) &&
		!strings.Contains(prefix, `\`) && strings.IndexFunc(prefix, unicode.IsControl) < 0)
}

type S3RepositoryCheck struct {
	Ready             bool  `json:"ready"`
	ObjectLockEnabled *bool `json:"objectLockEnabled,omitempty"`
	ProbeCleaned      bool  `json:"probeCleaned"`
}
