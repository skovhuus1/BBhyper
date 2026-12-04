package backup

import (
	"errors"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode"
)

const WebDAVConnectionRequestLimit = 96 << 10

var (
	ErrWebDAVRepository  = errors.New("the WebDAV backup repository is unavailable or has a different identity")
	ErrWebDAVPublication = errors.New("the WebDAV server failed the verified write and MOVE test")
	webDAVBearer         = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)
)

type WebDAVCredentials struct {
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	Token    string `json:"token,omitempty"`
}

func (credentials WebDAVCredentials) valid() bool {
	if credentials.Token != "" {
		return credentials.Username == "" && credentials.Password == "" && len(credentials.Token) <= 8192 && webDAVBearer.MatchString(credentials.Token)
	}
	return credentials.Username != "" && len(credentials.Username) <= 255 && !strings.ContainsRune(credentials.Username, ':') &&
		credentials.Password != "" && len(credentials.Password) <= 4096 &&
		strings.IndexFunc(credentials.Username, unicode.IsControl) < 0 && strings.IndexFunc(credentials.Password, unicode.IsControl) < 0
}

type WebDAVConnectionRequest struct {
	RepositoryID         string `json:"repositoryId"`
	Endpoint             string `json:"endpoint"`
	CertificateAuthority string `json:"certificateAuthority,omitempty"`
	Native               bool   `json:"native,omitempty"`
	WebDAVCredentials
}

func (request WebDAVConnectionRequest) Valid() bool {
	endpoint := parseWebDAVEndpoint(request.Endpoint)
	if !ValidID(request.RepositoryID) || endpoint == nil ||
		len(request.CertificateAuthority) > 64<<10 || !request.WebDAVCredentials.valid() {
		return false
	}
	return !request.Native || endpoint.Path == nativeBackupPath+request.RepositoryID+"/" &&
		request.CertificateAuthority != "" && nativeBackupToken.MatchString(request.Token)
}

func (request *WebDAVConnectionRequest) Clear() { request.WebDAVCredentials = WebDAVCredentials{} }

type WebDAVRegistrationRequest struct {
	WebDAVConnectionRequest
	Name             string `json:"name"`
	RecoveryIdentity string `json:"recoveryIdentity"`
}

func (request WebDAVRegistrationRequest) Valid() bool {
	return request.WebDAVConnectionRequest.Valid() && validRepositoryName(request.Name) &&
		len(request.RecoveryIdentity) > 0 && len(request.RecoveryIdentity) <= 1024
}

func (request *WebDAVRegistrationRequest) Clear() {
	request.WebDAVConnectionRequest.Clear()
	request.RecoveryIdentity = ""
}

type WebDAVRepositoryCheck struct {
	Ready          bool    `json:"ready"`
	ProbeCleaned   bool    `json:"probeCleaned"`
	AvailableBytes *uint64 `json:"availableBytes,omitempty"`
}

func parseWebDAVEndpoint(raw string) *url.URL {
	endpoint, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil ||
		endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" || endpoint.Opaque != "" || strings.Contains(raw, "#") {
		return nil
	}
	collection := strings.TrimSuffix(endpoint.Path, "/")
	encoded := strings.ToLower(endpoint.EscapedPath())
	if collection != "" && (!path.IsAbs(collection) || path.Clean(collection) != collection) || strings.ContainsRune(collection, '\\') ||
		strings.IndexFunc(collection, unicode.IsControl) >= 0 || strings.Contains(encoded, "%2f") || strings.Contains(encoded, "%5c") {
		return nil
	}
	endpoint.Path, endpoint.RawPath = collection+"/", ""
	return endpoint
}
