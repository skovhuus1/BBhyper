package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"filippo.io/age"
	"golang.org/x/sys/unix"
)

const webDAVProfileSuffix = ".webdav.json"
const webDAVRepositoryMarker = ".bbhyper-webdav-v1"

type webDAVRepositoryProfile struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Endpoint        string `json:"endpoint,omitempty"`
	CredentialsFile string `json:"credentialsFile"`
	IdentityFile    string `json:"identityFile"`
	CAFile          string `json:"caFile,omitempty"`
	Native          bool   `json:"native,omitempty"`
}

type nativeWebDAVCredentials struct {
	Endpoint             string `json:"endpoint"`
	CertificateAuthority string `json:"certificateAuthority"`
	Token                string `json:"token"`
}

func loadWebDAVProfile(root *os.Root, id string) (webDAVRepositoryProfile, error) {
	var profile webDAVRepositoryProfile
	if !ValidID(id) {
		return profile, ErrWebDAVRepository
	}
	raw, err := readMetadata(root, id+webDAVProfileSuffix, 24<<10)
	if err != nil {
		return profile, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&profile) != nil || decoder.Decode(new(any)) != io.EOF || profile.ID != id || !validRepositoryName(profile.Name) ||
		!validConfigPath(profile.CredentialsFile) || !validConfigPath(profile.IdentityFile) ||
		(profile.CAFile != "" && !validConfigPath(profile.CAFile)) {
		return webDAVRepositoryProfile{}, ErrWebDAVRepository
	}
	if profile.Native && (profile.Endpoint != "" || profile.CAFile != "") || !profile.Native && parseWebDAVEndpoint(profile.Endpoint) == nil {
		return webDAVRepositoryProfile{}, ErrWebDAVRepository
	}
	return profile, nil
}

type webDAVRepository struct {
	ctx         context.Context
	client      *http.Client
	transport   *http.Transport
	endpoint    *url.URL
	profile     webDAVRepositoryProfile
	credentials WebDAVCredentials
	keys        offsiteKeys
}

func connectWebDAVRepository(ctx context.Context, profile webDAVRepositoryProfile) (*webDAVRepository, error) {
	keys, err := readOffsiteKeys(profile.IdentityFile)
	if err != nil {
		return nil, err
	}
	limit := int64(24 << 10)
	if profile.Native {
		limit = WebDAVConnectionRequestLimit
	}
	raw, err := readPrivateConfig(profile.CredentialsFile, limit)
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	if profile.Native {
		var native nativeWebDAVCredentials
		if err := json.Unmarshal(raw, &native); err != nil {
			return nil, ErrWebDAVRepository
		}
		input := WebDAVConnectionRequest{RepositoryID: profile.ID, Native: true, Endpoint: native.Endpoint,
			CertificateAuthority: native.CertificateAuthority, WebDAVCredentials: WebDAVCredentials{Token: native.Token}}
		if !input.Valid() {
			return nil, ErrWebDAVRepository
		}
		profile.Endpoint = native.Endpoint
		remote, err := newWebDAVRepository(ctx, profile, input.WebDAVCredentials, []byte(native.CertificateAuthority))
		if err == nil {
			remote.keys = keys
		}
		return remote, err
	}
	var credentials WebDAVCredentials
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&credentials) != nil || decoder.Decode(new(any)) != io.EOF || !credentials.valid() {
		return nil, ErrWebDAVRepository
	}
	var pem []byte
	if profile.CAFile != "" {
		pem, err = readPrivateConfig(profile.CAFile, 64<<10)
		if err != nil || len(pem) == 0 {
			return nil, errors.Join(ErrWebDAVRepository, err)
		}
	}
	remote, err := newWebDAVRepository(ctx, profile, credentials, pem)
	if err != nil {
		return nil, err
	}
	remote.keys = keys
	return remote, nil
}

func newWebDAVRepository(ctx context.Context, profile webDAVRepositoryProfile, creds WebDAVCredentials, pem []byte) (*webDAVRepository, error) {
	endpoint := parseWebDAVEndpoint(profile.Endpoint)
	if endpoint == nil || !creds.valid() {
		return nil, ErrWebDAVRepository
	}
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if len(pem) != 0 {
		tlsConfig.RootCAs = x509.NewCertPool()
		if !tlsConfig.RootCAs.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%w: invalid WebDAV certificate authority", ErrWebDAVRepository)
		}
	}
	transport := &http.Transport{
		DialContext:     (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig: tlsConfig, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: time.Minute,
		IdleConnTimeout: time.Minute, MaxIdleConnsPerHost: 4, DisableCompression: true, ForceAttemptHTTP2: true,
	}
	return &webDAVRepository{ctx: ctx, transport: transport, endpoint: endpoint, profile: profile, credentials: creds,
		client: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (r *webDAVRepository) close() {
	r.transport.CloseIdleConnections()
	r.credentials = WebDAVCredentials{}
}

func (r *webDAVRepository) recipients() []age.Recipient { return r.keys.recipients() }

func (r *webDAVRepository) location(name string) string {
	endpoint := *r.endpoint
	endpoint.Path += name
	return endpoint.String()
}

func (r *webDAVRepository) request(ctx context.Context, method, name string, body io.Reader, length int64, headers http.Header) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, r.location(name), body)
	if err != nil {
		return nil, ErrWebDAVRepository
	}
	request.ContentLength = length
	if section, ok := body.(*io.SectionReader); ok {
		source, offset, size := section.Outer()
		request.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(io.NewSectionReader(source, offset, size)), nil
		}
	}
	if headers != nil {
		request.Header = headers.Clone()
	}
	if r.credentials.Token != "" {
		request.Header.Set("Authorization", "Bearer "+r.credentials.Token)
	} else {
		request.SetBasicAuth(r.credentials.Username, r.credentials.Password)
	}
	for {
		response, err := r.client.Do(request)
		if err != nil || !r.profile.Native {
			return response, err
		}
		if response.Header.Get(nativeBackupHeader) != nativeBackupVersion {
			response.Body.Close()
			return nil, ErrWebDAVRepository
		}
		if response.StatusCode != http.StatusServiceUnavailable || response.Header.Get("Retry-After") != "2" ||
			(request.Body != nil && request.Body != http.NoBody && request.GetBody == nil) {
			return response, nil
		}
		response.Body.Close()
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
		request = request.Clone(ctx)
		if request.GetBody != nil {
			request.Body, err = request.GetBody()
			if err != nil {
				return nil, err
			}
		}
	}
}

func readWebDAVStatus(response *http.Response, method string, expected ...int) error {
	for _, status := range expected {
		if response.StatusCode == status {
			return nil
		}
	}
	switch response.StatusCode {
	case http.StatusNotFound, http.StatusGone:
		return os.ErrNotExist
	case http.StatusPreconditionFailed:
		if method == "MOVE" {
			return os.ErrExist
		}
	case http.StatusInsufficientStorage:
		return unix.ENOSPC
	}
	return fmt.Errorf("%w: %s HTTP %d", ErrWebDAVRepository, method, response.StatusCode)
}

func (r *webDAVRepository) openFile(name string) (io.ReadCloser, error) {
	response, err := r.request(r.ctx, http.MethodGet, name, nil, 0, nil)
	if err != nil {
		return nil, err
	}
	if err := readWebDAVStatus(response, http.MethodGet, http.StatusOK); err != nil {
		response.Body.Close()
		return nil, err
	}
	return response.Body, nil
}

func (r *webDAVRepository) verifyBytes(name string, expected []byte) error {
	file, err := r.openFile(name)
	if err != nil {
		return err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, int64(len(expected)+1)))
	if err != nil || !bytes.Equal(raw, expected) {
		return errors.Join(ErrIntegrity, err)
	}
	return nil
}

func (r *webDAVRepository) put(name string, data io.Reader, size int64) error {
	response, err := r.request(r.ctx, http.MethodPut, name, data, size, http.Header{"Content-Type": {"application/octet-stream"}})
	if err != nil {
		return err
	}
	defer response.Body.Close()
	return readWebDAVStatus(response, http.MethodPut, http.StatusCreated, http.StatusNoContent)
}

func (r *webDAVRepository) move(source, destination string) error {
	response, err := r.request(r.ctx, "MOVE", source, nil, 0, http.Header{"Destination": {r.location(destination)}, "Overwrite": {"F"}})
	if err != nil {
		return err
	}
	defer response.Body.Close()
	return readWebDAVStatus(response, "MOVE", http.StatusCreated)
}

func (r *webDAVRepository) remove(name string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), 4*time.Second)
	defer cancel()
	return r.removeWithContext(ctx, name)
}

func (r *webDAVRepository) removeWithContext(ctx context.Context, name string) error {
	response, err := r.request(ctx, http.MethodDelete, name, nil, 0, nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	return readWebDAVStatus(response, http.MethodDelete, http.StatusOK, http.StatusNoContent, http.StatusNotFound, http.StatusGone)
}

type webDAVProperties struct {
	XMLName   xml.Name `xml:"DAV: multistatus"`
	Responses []struct {
		Href  string `xml:"DAV: href"`
		Props []struct {
			Status string `xml:"DAV: status"`
			Value  struct {
				Kind struct {
					Directory *struct{} `xml:"DAV: collection"`
				} `xml:"DAV: resourcetype"`
				Available string `xml:"DAV: quota-available-bytes"`
			} `xml:"DAV: prop"`
		} `xml:"DAV: propstat"`
	} `xml:"DAV: response"`
}

func (r *webDAVRepository) properties(depth string) (webDAVProperties, error) {
	const names = `<d:propfind xmlns:d="DAV:"><d:prop><d:resourcetype/><d:quota-available-bytes/></d:prop></d:propfind>`
	response, err := r.request(r.ctx, "PROPFIND", "", strings.NewReader(names), int64(len(names)),
		http.Header{"Depth": {depth}, "Content-Type": {"application/xml; charset=utf-8"}})
	if err != nil {
		return webDAVProperties{}, err
	}
	defer response.Body.Close()
	if err := readWebDAVStatus(response, "PROPFIND", http.StatusMultiStatus); err != nil {
		return webDAVProperties{}, err
	}
	var result webDAVProperties
	reader := &io.LimitedReader{R: response.Body, N: 2<<20 + 1}
	if err := xml.NewDecoder(reader).Decode(&result); err != nil || reader.N == 0 || len(result.Responses) == 0 {
		return webDAVProperties{}, errors.Join(ErrWebDAVRepository, err)
	}
	return result, nil
}

func (r *webDAVRepository) available() (*uint64, error) {
	properties, err := r.properties("0")
	if err != nil {
		return nil, err
	}
	var directory bool
	var available *uint64
	for _, item := range properties.Responses {
		for _, prop := range item.Props {
			status := strings.Fields(prop.Status)
			if len(status) < 2 || status[1] != "200" {
				continue
			}
			directory = directory || prop.Value.Kind.Directory != nil
			if n, err := strconv.ParseUint(strings.TrimSpace(prop.Value.Available), 10, 64); err == nil {
				available = &n
			}
		}
	}
	if !directory {
		return nil, ErrWebDAVRepository
	}
	return available, nil
}

func (r *webDAVRepository) checkDestination() error {
	_, err := r.available()
	return err
}

func (r *webDAVRepository) ensureUnclaimed() error {
	listing, err := r.properties("1")
	if err != nil {
		return err
	}
	for _, item := range listing.Responses {
		address, err := url.Parse(item.Href)
		if err != nil || address.Path == "" {
			return ErrWebDAVRepository
		}
		if strings.TrimSuffix(address.Path, "/") == strings.TrimSuffix(r.endpoint.Path, "/") {
			continue
		}
		name := path.Base(address.Path)
		id, archive := strings.CutSuffix(name, ".bbh.age")
		if archive && ValidID(id) || name == managedIdentity || name == sftpRepositoryMarker || name == mountedNFS.marker() || name == mountedSMB.marker() {
			return ErrWebDAVRepository
		}
	}
	return nil
}

func (r *webDAVRepository) checkMarker(create bool) error {
	want := []byte(r.profile.ID + "\n")
	err := r.verifyBytes(webDAVRepositoryMarker, want)
	if !errors.Is(err, os.ErrNotExist) || !create {
		return err
	}
	if err := r.ensureUnclaimed(); err != nil {
		return err
	}
	staging := webDAVStagingName()
	defer func() { _ = r.remove(staging) }()
	if err := r.put(staging, bytes.NewReader(want), int64(len(want))); err != nil {
		return err
	}
	if err := r.verifyBytes(staging, want); err != nil {
		return err
	}
	if err := r.move(staging, webDAVRepositoryMarker); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return r.verifyBytes(webDAVRepositoryMarker, want)
}

func webDAVStagingName() string {
	var nonce [16]byte
	rand.Read(nonce[:])
	return fmt.Sprintf(".bbhyper-webdav-%x", nonce)
}

func (r *webDAVRepository) readPoint(name string, input VerificationRequest, stage *Stage) (Manifest, error) {
	file, err := r.openFile(name)
	if err != nil {
		return Manifest{}, err
	}
	defer file.Close()
	return readOffsiteArchive(r.ctx, file, input.PointID, input.ManifestSHA256, stage, r.keys.identities...)
}
