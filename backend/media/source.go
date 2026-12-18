package media

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"virtualization-platform/compute-engine"
)

type Request struct {
	URL          string              `json:"url"`
	Name         string              `json:"name"`
	SHA256       string              `json:"sha256,omitempty"`
	SHA512       string              `json:"sha512,omitempty"`
	Signature    *PublisherSignature `json:"publisherSignature,omitempty"`
	MiBPerSecond int64               `json:"mibPerSecond,omitempty"`
	Temporary    bool                `json:"temporary,omitempty"`
	StorageID    string              `json:"storageId,omitempty"`
	Auth         *SourceAuth         `json:"auth,omitempty"`
	requireOwner bool
}

type SourceAuth struct {
	Kind     string `json:"kind"`
	Username string `json:"username,omitempty"`
	Secret   string `json:"secret"`
}

var bearerToken = regexp.MustCompile(`^[a-zA-Z0-9._~+/-]+=*$`)

func (a SourceAuth) valid() bool {
	if a.Secret == "" || len(a.Secret) > 2048 {
		return false
	}
	switch a.Kind {
	case "bearer":
		return a.Username == "" && bearerToken.MatchString(a.Secret)
	case "basic":
		return a.Username != "" && len(a.Username) <= 256 && !strings.Contains(a.Username, ":") &&
			strings.IndexFunc(a.Username, unicode.IsControl) < 0 && strings.IndexFunc(a.Secret, unicode.IsControl) < 0
	default:
		return false
	}
}

type Error struct {
	Code string `json:"code"`
}

func (e Error) Error() string { return e.Code }

func ValidChecksum(value string) bool { return compute.ValidMediaDigest(value) }

func ValidSHA512(value string) bool {
	return len(value) == 128 && ValidChecksum(value[:64]) && ValidChecksum(value[64:])
}

func (r Request) Normalize() (Request, error) {
	r.URL = strings.TrimSpace(r.URL)
	source, err := endpoint(r.URL)
	r.Name = strings.TrimSpace(r.Name)
	if err != nil {
		return Request{}, err
	}
	if r.Auth != nil && (r.Temporary || !r.Auth.valid()) {
		return Request{}, Error{Code: "invalid_iso_auth"}
	}
	if r.Name == "" {
		r.Name = path.Base(source.Path)
	}
	r.SHA256 = strings.ToLower(strings.TrimSpace(r.SHA256))
	r.SHA512 = strings.ToLower(strings.TrimSpace(r.SHA512))
	if !compute.ValidMediaName(r.Name) || ((r.SHA256 != "" || r.Temporary || r.SHA512 != "") && !ValidChecksum(r.SHA256)) ||
		(r.SHA512 != "" && !ValidSHA512(r.SHA512)) ||
		(r.Signature != nil && (!ValidChecksum(r.SHA256) || !r.Signature.Valid() || r.Auth != nil)) ||
		r.MiBPerSecond < 0 || r.MiBPerSecond > 10000 || r.StorageID != "" && !compute.ValidID(r.StorageID) {
		return Request{}, Error{Code: "invalid_iso"}
	}
	return r, nil
}

func endpoint(raw string) (*url.URL, error) {
	parsed, err := url.Parse(raw)
	if err != nil || len(raw) > 4096 || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil ||
		parsed.Fragment != "" || parsed.Opaque != "" || strings.Contains(parsed.Hostname(), "%") {
		return nil, Error{Code: "invalid_iso_source"}
	}
	if port := parsed.Port(); port != "" {
		if number, err := strconv.ParseUint(port, 10, 16); err != nil || number == 0 {
			return nil, Error{Code: "invalid_iso_source"}
		}
	}
	return parsed, nil
}

var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}
var globalIPv6 = netip.MustParsePrefix("2000::/3")

// PublicIP rejects private and special-use addresses for Internet-only downloads and notifications.
func PublicIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || (addr.Is6() && !globalIPv6.Contains(addr)) {
		return false
	}
	for _, block := range reserved {
		if block.Contains(addr) {
			return false
		}
	}
	return true
}

func sourceClient(approved bool) *http.Client {
	dial := DialPublic
	if approved {
		dial = func(ctx context.Context, network, target string) (net.Conn, error) {
			return dialAllowed(ctx, network, target, privateSourceIP)
		}
	}
	return &http.Client{
		Transport: &http.Transport{
			DialContext: dial, TLSHandshakeTimeout: 10 * time.Second,
			ResponseHeaderTimeout: 20 * time.Second, IdleConnTimeout: 30 * time.Second,
			DisableCompression: true, MaxIdleConns: 8,
		},
		CheckRedirect: func(request *http.Request, prior []*http.Request) error {
			if len(prior) >= 5 {
				return Error{Code: "invalid_iso_source"}
			}
			request.Header.Del("Referer")
			target, err := endpoint(request.URL.String())
			if err != nil {
				return err
			}
			if approved && httpsOrigin(target) != httpsOrigin(prior[0].URL) {
				return Error{Code: "iso_source_redirect"}
			}
			if IsMicrosoftDownloadHost(prior[0].URL.Host) && !IsMicrosoftDownloadHost(target.Host) {
				return Error{Code: "iso_source_redirect"}
			}
			return nil
		},
	}
}

func IsMicrosoftDownloadHost(host string) bool {
	switch strings.ToLower(host) {
	case "software.download.prss.microsoft.com", "software-static.download.prss.microsoft.com", "software-download.microsoft.com",
		"software.download.microsoft.com", "download.microsoft.com":
		return true
	default:
		return false
	}
}

// DialPublic resolves a name once and dials only a checked address from that answer.
func DialPublic(ctx context.Context, network, target string) (net.Conn, error) {
	return dialAllowed(ctx, network, target, PublicIP)
}

func privateSourceIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	return PublicIP(addr) || addr.IsPrivate()
}

func httpsOrigin(source *url.URL) string {
	port := source.Port()
	if port == "" {
		port = "443"
	} else {
		port = strings.TrimLeft(port, "0")
	}
	return net.JoinHostPort(strings.ToLower(source.Hostname()), port)
}

func dialAllowed(ctx context.Context, network, target string, allowed func(netip.Addr) bool) (net.Conn, error) {
	name, port, err := net.SplitHostPort(target)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", name)
	if err != nil {
		return nil, err
	}
	var dialError error
	for _, ip := range addresses {
		if !allowed(ip) {
			continue
		}
		conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return idleConnection{conn}, nil
		}
		dialError = errors.Join(dialError, err)
	}
	if dialError != nil {
		return nil, dialError
	}
	return nil, Error{Code: "iso_source_blocked"}
}

type idleConnection struct{ net.Conn }

func (c idleConnection) Read(buffer []byte) (int, error) {
	if err := c.SetReadDeadline(time.Now().Add(25 * time.Second)); err != nil {
		return 0, err
	}
	return c.Conn.Read(buffer)
}

// OpenDiskURL uses the same public-only dialer and redirect checks as ISO
// downloads. The caller streams the response and never persists a signed URL.
func OpenDiskURL(ctx context.Context, raw string) (*http.Response, error) {
	target, err := endpoint(raw)
	if err != nil {
		return nil, err
	}
	client := sourceClient(false)
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, "GET", target.String(), nil)
	if err != nil {
		return nil, err
	}
	response, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Encoding") != "" {
		response.Body.Close()
		return nil, Error{Code: "invalid_iso_source"}
	}
	return response, nil
}
