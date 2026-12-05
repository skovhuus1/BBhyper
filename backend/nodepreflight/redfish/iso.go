package redfish

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"

	update "virtualization-platform/update-engine"
)

type VerifiedISO struct {
	url     string
	Version string
	SHA256  string
}

// VerifyISO verifies the signed release metadata and streams the exact ISO URL
// the BMC will receive. Use an immutable URL backed by a server the BMC trusts.
func VerifyISO(ctx context.Context, address string, rootsPEM, manifest, signature []byte, key ed25519.PublicKey) (VerifiedISO, error) {
	release, err := update.VerifyManifest(manifest, signature, key)
	if err != nil {
		return VerifiedISO{}, err
	}
	target, err := httpsURL(address)
	if err != nil {
		return VerifiedISO{}, err
	}
	if target.Path == "" || target.Path == "/" {
		return VerifiedISO{}, errors.New("provide a complete HTTPS URL to the installer ISO")
	}
	var roots *x509.CertPool
	if len(rootsPEM) != 0 {
		roots = x509.NewCertPool()
		if !roots.AppendCertsFromPEM(rootsPEM) {
			return VerifiedISO{}, errors.New("invalid trust certificate for the ISO server")
		}
	}
	var artifact update.Asset
	for _, current := range release.Artifacts {
		if current.Name == update.Image {
			artifact = current
			break
		}
	}
	if artifact.Size <= 0 {
		return VerifiedISO{}, errors.New("signed manifest has no installer ISO")
	}
	client := httpsClient(roots)
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return VerifiedISO{}, errors.New("could not construct ISO verification request")
	}
	resp, err := client.Do(req)
	if err != nil {
		return VerifiedISO{}, errors.New("could not connect to the HTTPS ISO server")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return VerifiedISO{}, fmt.Errorf("HTTPS ISO server returned HTTP %d", resp.StatusCode)
	}
	encoding := resp.Header.Get("Content-Encoding")
	if encoding != "" && encoding != "identity" || resp.ContentLength >= 0 && resp.ContentLength != artifact.Size {
		return VerifiedISO{}, errors.New("HTTPS ISO encoding or size differs from the signed manifest")
	}
	hash := sha256.New()
	if _, err := io.CopyN(hash, resp.Body, artifact.Size); err != nil {
		return VerifiedISO{}, errors.New("could not read the full signed installer ISO")
	}
	var excess [1]byte
	if _, err := io.ReadFull(resp.Body, excess[:]); err != io.EOF || hex.EncodeToString(hash.Sum(nil)) != artifact.SHA256 {
		return VerifiedISO{}, errors.New("HTTPS ISO bytes differ from the signed manifest")
	}
	return VerifiedISO{url: target.String(), Version: release.Version, SHA256: artifact.SHA256}, nil
}
