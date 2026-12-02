package media

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strings"
	"time"

	"virtualization-platform/compute-engine"
)

type Request struct {
	URL          string `json:"url"`
	Name         string `json:"name"`
	SHA256       string `json:"sha256,omitempty"`
	MiBPerSecond int64  `json:"mibPerSecond,omitempty"`
	Temporary    bool   `json:"temporary,omitempty"`
	requireOwner bool
}

type Error struct {
	Code string `json:"code"`
}

func (e Error) Error() string { return e.Code }

func ValidChecksum(value string) bool { return compute.ValidMediaDigest(value) }

func (r Request) Normalize() (Request, error) {
	r.URL = strings.TrimSpace(r.URL)
	source, err := endpoint(r.URL)
	r.Name = strings.TrimSpace(r.Name)
	if err != nil {
		return Request{}, err
	}
	if r.Name == "" {
		r.Name = path.Base(source.Path)
	}
	r.SHA256 = strings.ToLower(strings.TrimSpace(r.SHA256))
	if !compute.ValidMediaName(r.Name) || ((r.SHA256 != "" || r.Temporary) && !ValidChecksum(r.SHA256)) ||
		r.MiBPerSecond < 0 || r.MiBPerSecond > 10000 {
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
	if address, err := netip.ParseAddr(parsed.Hostname()); err == nil && !PublicIP(address) {
		return nil, Error{Code: "iso_source_blocked"}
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

func publicClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext: DialPublic, TLSHandshakeTimeout: 10 * time.Second,
			ResponseHeaderTimeout: 20 * time.Second, IdleConnTimeout: 30 * time.Second,
			DisableCompression: true, MaxIdleConns: 8,
		},
		CheckRedirect: func(request *http.Request, prior []*http.Request) error {
			if len(prior) >= 5 {
				return Error{Code: "invalid_iso_source"}
			}
			request.Header.Del("Referer")
			_, err := endpoint(request.URL.String())
			return err
		},
	}
}

// DialPublic resolves a name once and dials only a checked address from that answer.
func DialPublic(ctx context.Context, network, target string) (net.Conn, error) {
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
		if !PublicIP(ip) {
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
