package agent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math/big"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"virtualization-platform/backend/media"
	"virtualization-platform/compute-engine"
)

const (
	isoPeerPath  = "/v1/iso-peer/"
	isoPeerTTL   = 12*time.Hour + 5*time.Minute
	maxISOGrants = 64
)

type ISOOfferRequest struct {
	Source      compute.ExternalISO `json:"source"`
	Destination string              `json:"destination"`
}

func (r ISOOfferRequest) valid() bool { return r.Source.Valid() && media.ValidChecksum(r.Destination) }

type PeerISOSource struct {
	HostID               string              `json:"hostId"`
	File                 compute.ExternalISO `json:"file"`
	DestinationStorageID string              `json:"destinationStorageId,omitempty"`
}

func (s PeerISOSource) Valid() bool {
	return ValidID(s.HostID) && s.File.Valid() && (s.DestinationStorageID == "" || ValidID(s.DestinationStorageID))
}

type ISOOffer struct {
	Token  string `json:"token"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

func (o ISOOffer) valid() bool {
	return ValidToken(o.Token) && media.ValidChecksum(o.SHA256) && o.Bytes >= 17*2048 && o.Bytes%2048 == 0
}

type isoGrant struct {
	request ISOOfferRequest
	offer   ISOOffer
	until   time.Time
}

type ISOPeer struct {
	controller  *x509.CertPool
	certificate tls.Certificate
	pin         string
	open        func(compute.ExternalISO) (*os.File, error)
	fingerprint func(context.Context, compute.ExternalISO) (string, int64, error)
	grants      map[string]isoGrant
	replica     *replicaPeer
	mu          sync.Mutex
}

func NewISOPeer(controller *x509.CertPool) (*ISOPeer, error) {
	if controller == nil {
		return nil, errors.New("ISO transfer requires controller trust")
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	cert := &x509.Certificate{SerialNumber: serial, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().AddDate(1, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	encoded, err := x509.CreateCertificate(rand.Reader, cert, cert, public, private)
	if err != nil {
		return nil, err
	}
	return &ISOPeer{controller: controller, certificate: tls.Certificate{Certificate: [][]byte{encoded}, PrivateKey: private},
		pin: isoCertPin(encoded), open: compute.OpenExternalISO, fingerprint: compute.FingerprintExternalISO,
		grants: make(map[string]isoGrant), replica: newReplicaPeer()}, nil
}

func isoCertPin(certificate []byte) string {
	sum := sha256.Sum256(certificate)
	return hex.EncodeToString(sum[:])
}

func (p *ISOPeer) trustedController(state *tls.ConnectionState) bool {
	if state == nil || len(state.PeerCertificates) == 0 {
		return false
	}
	intermediates := x509.NewCertPool()
	for _, cert := range state.PeerCertificates[1:] {
		intermediates.AddCert(cert)
	}
	_, err := state.PeerCertificates[0].Verify(x509.VerifyOptions{Roots: p.controller, Intermediates: intermediates,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}})
	return err == nil
}

func (p *ISOPeer) TLS(base *tls.Config) *tls.Config {
	config := base.Clone()
	config.ClientAuth = tls.RequireAnyClientCert
	config.VerifyConnection = func(state tls.ConnectionState) error {
		if p.trustedController(&state) {
			return nil
		}
		if len(state.PeerCertificates) != 0 && p.hasGrant(isoCertPin(state.PeerCertificates[0].Raw)) {
			return nil
		}
		return errors.New("untrusted BBHyper client certificate")
	}
	return config
}

func (p *ISOPeer) hasGrant(pin string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, grant := range p.grants {
		if grant.request.Destination == pin && time.Now().Before(grant.until) {
			return true
		}
	}
	return p.replicaGrantForPin(pin, time.Now())
}

func (p *ISOPeer) Handler(controller http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id, found := strings.CutPrefix(r.URL.Path, isoPeerPath); found {
			p.serveISO(w, r, id)
			return
		}
		if id, found := strings.CutPrefix(r.URL.Path, replicaPeerPath); found {
			p.serveReplica(w, r, id)
			return
		}
		if !p.trustedController(r.TLS) {
			http.Error(w, "Management client certificate required", http.StatusForbidden)
			return
		}
		controller.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), controllerTLSKey{}, true)))
	})
}

type controllerTLSKey struct{}

func verifiedControllerTLS(r *http.Request) bool {
	// Peer TLS uses a custom verifier, so it authenticates the controller
	// without populating the standard library's VerifiedChains field.
	return r.TLS != nil && (len(r.TLS.VerifiedChains) > 0 || r.Context().Value(controllerTLSKey{}) == true)
}

func (p *ISOPeer) prepare(ctx context.Context, id string, input ISOOfferRequest) (ISOOffer, error) {
	digest, size, err := p.fingerprint(ctx, input.Source)
	if err != nil {
		return ISOOffer{}, isoLibraryError(err)
	}
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return ISOOffer{}, err
	}
	offer := ISOOffer{Token: base64.RawURLEncoding.EncodeToString(key[:]), SHA256: digest, Bytes: size}
	if !offer.valid() {
		return ISOOffer{}, VMError{"vm_iso_format"}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	for id, grant := range p.grants {
		if !now.Before(grant.until) {
			delete(p.grants, id)
		}
	}
	if active, ok := p.grants[id]; ok {
		if active.request.Source != input.Source {
			return ISOOffer{}, VMError{"vm_iso_changed"}
		}
	} else if len(p.grants) >= maxISOGrants {
		return ISOOffer{}, VMError{"host_busy"}
	}
	p.grants[id] = isoGrant{request: input, offer: offer, until: now.Add(isoPeerTTL)}
	return offer, nil
}

func (p *ISOPeer) revoke(id, token string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if current, ok := p.grants[id]; ok && subtle.ConstantTimeCompare([]byte(token), []byte(current.offer.Token)) == 1 {
		delete(p.grants, id)
	}
}

func (p *ISOPeer) serveISO(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet || !ValidID(id) || r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		http.NotFound(w, r)
		return
	}
	p.mu.Lock()
	grant, found := p.grants[id]
	p.mu.Unlock()
	token, present := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !found || !present || len(r.Header.Values("Authorization")) != 1 || !time.Now().Before(grant.until) ||
		isoCertPin(r.TLS.PeerCertificates[0].Raw) != grant.request.Destination || subtle.ConstantTimeCompare([]byte(token), []byte(grant.offer.Token)) != 1 {
		http.NotFound(w, r)
		return
	}
	file, err := p.open(grant.request.Source)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	_ = http.NewResponseController(w).SetWriteDeadline(grant.until)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("ETag", `"`+grant.offer.SHA256+`"`)
	http.ServeContent(w, r, "media.iso", time.Time{}, file)
}
