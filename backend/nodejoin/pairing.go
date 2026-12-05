package nodejoin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

const PairingPath = "/api/v1/node-joins/profile"

var ErrPairing = errors.New("the installer could not retrieve a trusted host profile")

type PairingTarget struct {
	SystemUUID string `json:"systemUuid"`
	Version    string `json:"version"`
}

func PairingCode(origin, certificate, secret string) (string, error) {
	if _, ok := SecretDigest(secret); !ok {
		return "", ErrPairing
	}
	digest, err := pairingCertificatePin(origin, certificate)
	if err != nil {
		return "", err
	}
	return origin + "/#bbh1." + secret + "." + base64.RawURLEncoding.EncodeToString(digest[:]), nil
}

func pairingCertificatePin(origin, certificate string) ([sha256.Size]byte, error) {
	host, err := httpsOrigin(origin)
	if err != nil {
		return [sha256.Size]byte{}, ErrPairing
	}
	block, _ := pem.Decode([]byte(certificate))
	if block == nil || block.Type != "CERTIFICATE" {
		return [sha256.Size]byte{}, ErrPairing
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil || verifyPairingCertificate(cert, host) != nil {
		return [sha256.Size]byte{}, ErrPairing
	}
	return sha256.Sum256(cert.Raw), nil
}

func verifyPairingCertificate(cert *x509.Certificate, host string) error {
	pinned := x509.NewCertPool()
	pinned.AddCert(cert)
	_, err := cert.Verify(x509.VerifyOptions{Roots: pinned, DNSName: host, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}})
	return err
}

// FetchPairedProfile sends the credential only after validating the exact leaf
// certificate copied from management. The fragment never goes over the network.
func FetchPairedProfile(ctx context.Context, code string, target PairingTarget) ([]byte, error) {
	if !PhysicalID(target.SystemUUID) || len(target.Version) == 0 || len(target.Version) > 64 || len(code) > 1200 {
		return nil, ErrPairing
	}
	origin, fragment, _ := strings.Cut(strings.TrimSpace(code), "/#bbh1.")
	secret, fingerprint, _ := strings.Cut(fragment, ".")
	pin, pinErr := base64.RawURLEncoding.Strict().DecodeString(fingerprint)
	if _, ok := SecretDigest(secret); !ok || pinErr != nil || len(pin) != sha256.Size {
		return nil, ErrPairing
	}
	data, err := requestPairing(ctx, target, origin, PairingPath, pin, secret, MaxProfileSize)
	if err != nil {
		return nil, err
	}
	if !validPairedProfile(data, origin, target) {
		clear(data)
		return nil, ErrPairing
	}
	return data, nil
}

func requestPairing(ctx context.Context, input any, origin, path string, pin []byte, secret string, limit int64) ([]byte, error) {
	host, err := httpsOrigin(origin)
	if err != nil || len(pin) != sha256.Size {
		return nil, ErrPairing
	}
	transport := &http.Transport{
		TLSHandshakeTimeout: 8 * time.Second,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			// A site can use its own certificate. Verification is replaced
			// with exact pinning, hostname, time and server-use checks.
			InsecureSkipVerify: true,
			VerifyConnection: func(state tls.ConnectionState) error {
				if len(state.PeerCertificates) == 0 {
					return ErrPairing
				}
				cert := state.PeerCertificates[0]
				actual := sha256.Sum256(cert.Raw)
				if subtle.ConstantTimeCompare(pin, actual[:]) != 1 {
					return ErrPairing
				}
				return verifyPairingCertificate(cert, host)
			},
		},
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	encoded, err := json.Marshal(input)
	if err != nil {
		return nil, ErrPairing
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+path, bytes.NewReader(encoded))
	if err != nil {
		return nil, ErrPairing
	}
	if secret != "" {
		request.Header.Set("Authorization", "Bearer "+secret)
	}
	request.Header.Set("Origin", origin)
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return nil, ErrPairing
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, ErrPairing
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil || int64(len(data)) > limit {
		clear(data)
		return nil, ErrPairing
	}
	return data, nil
}

func validPairedProfile(data []byte, origin string, target PairingTarget) bool {
	profile, err := DecodeProfile(bytes.NewReader(data))
	return err == nil && profile.Origin == origin && profile.SystemUUID == target.SystemUUID &&
		profile.Version == target.Version && time.Now().Before(profile.ExpiresAt)
}
