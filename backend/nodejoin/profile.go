// Package nodejoin defines the profile exchanged between management and a freshly installed host.
package nodejoin

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

const (
	Port           = "9450"
	MaxProfileSize = 192 << 10
)

var (
	ErrProfile  = errors.New("invalid or untrusted BBHyper management profile")
	ErrIdentity = errors.New("installed BBHyper host does not match the approved profile")
	uuid        = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
)

type Profile struct {
	Schema         int       `json:"schema"`
	LaunchID       string    `json:"launchId"`
	SystemUUID     string    `json:"systemUuid"`
	Version        string    `json:"version"`
	NodeAddress    string    `json:"nodeAddress"`
	Origin         string    `json:"origin"`
	WebTrust       string    `json:"webTrust"`
	ControllerCert string    `json:"controllerCertificate"`
	Secret         string    `json:"secret"`
	ExpiresAt      time.Time `json:"expiresAt"`
}

type Claim struct {
	AgentID     string `json:"agentId"`
	Token       string `json:"agentToken"`
	Certificate string `json:"agentCertificate"`
}

type Receipt struct {
	HostID string `json:"hostId"`
}

func PhysicalID(value string) bool {
	return uuid.MatchString(value) && value != "00000000-0000-0000-0000-000000000000" && value != "ffffffff-ffff-ffff-ffff-ffffffffffff"
}

func SystemUUID() string {
	data, _ := os.ReadFile("/sys/class/dmi/id/product_uuid")
	id := strings.ToLower(strings.TrimSpace(string(data)))
	if PhysicalID(id) {
		return id
	}
	return ""
}

func Address(value string) (netip.Addr, bool) {
	address, err := netip.ParseAddr(value)
	return address, err == nil && address.Is4() && address.IsGlobalUnicast() &&
		!address.IsLoopback() && !address.IsLinkLocalUnicast() && address.String() == value
}

func Endpoint(address string) string { return "https://" + net.JoinHostPort(address, Port) }

func RandomSecret() (string, error) {
	var raw [32]byte
	_, err := rand.Read(raw[:])
	defer clear(raw[:])
	return base64.RawURLEncoding.EncodeToString(raw[:]), err
}

func SecretDigest(value string) ([sha256.Size]byte, bool) {
	var raw [32]byte
	defer clear(raw[:])
	if len(value) != base64.RawURLEncoding.EncodedLen(len(raw)) {
		return [sha256.Size]byte{}, false
	}
	n, err := base64.RawURLEncoding.Strict().Decode(raw[:], []byte(value))
	if err != nil || n != len(raw) {
		return [sha256.Size]byte{}, false
	}
	return sha256.Sum256(raw[:]), true
}

func httpsOrigin(value string) (string, error) {
	origin, err := url.Parse(value)
	if err != nil || origin.Scheme != "https" || origin.Hostname() == "" || origin.User != nil ||
		origin.RawQuery != "" || origin.ForceQuery || strings.Contains(value, "#") ||
		origin.Opaque != "" || origin.Path != "" || origin.RawPath != "" || strings.Contains(origin.Hostname(), "%") {
		return "", ErrProfile
	}
	return origin.Hostname(), nil
}

func (p Profile) Validate() error {
	if p.Schema != 1 || !PhysicalID(p.LaunchID) || !PhysicalID(p.SystemUUID) || len(p.Version) == 0 || len(p.Version) > 64 ||
		p.ExpiresAt.IsZero() || len(p.Origin) > 1024 || len(p.ControllerCert) > 16<<10 || len(p.WebTrust) > 128<<10 {
		return ErrProfile
	}
	if _, ok := Address(p.NodeAddress); !ok {
		return ErrProfile
	}
	if _, ok := SecretDigest(p.Secret); !ok {
		return ErrProfile
	}
	if _, err := httpsOrigin(p.Origin); err != nil {
		return err
	}
	if _, err := p.WebRoots(); err != nil {
		return err
	}
	_, err := Leaf(p.ControllerCert, x509.ExtKeyUsageClientAuth, "")
	return err
}

func (p Profile) WebRoots() (*x509.CertPool, error) {
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(p.WebTrust)) {
		return nil, ErrProfile
	}
	return roots, nil
}

func Leaf(certificate string, usage x509.ExtKeyUsage, ip string) (*x509.Certificate, error) {
	block, rest := pem.Decode([]byte(certificate))
	if block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, ErrProfile
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil || cert.IsCA {
		return nil, ErrProfile
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	_, err = cert.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{usage}, DNSName: ip})
	if err != nil {
		return nil, ErrProfile
	}
	return cert, nil
}

func DecodeProfile(reader io.Reader) (Profile, error) {
	var p Profile
	limited := &io.LimitedReader{R: reader, N: MaxProfileSize + 1}
	decoder := json.NewDecoder(limited)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil {
		return Profile{}, ErrProfile
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) || limited.N == 0 {
		return Profile{}, ErrProfile
	}
	return p, p.Validate()
}
