package cluster

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/url"
	"time"
)

const MaxQuorumCSR = 24 << 10

type QuorumKeyRequest struct {
	ID        string `json:"id"`
	ClusterID string `json:"clusterId"`
	NodeID    string `json:"nodeId"`
	MemberID  string `json:"memberId"`
	PeerURL   string `json:"peerUrl"`
	ClientURL string `json:"clientUrl"`
}

func (r QuorumKeyRequest) Valid() bool {
	peer, client := validatedNodeURL(r.PeerURL), validatedNodeURL(r.ClientURL)
	_, member := membershipID(r.MemberID)
	return uuidPattern.MatchString(r.ID) && uuidPattern.MatchString(r.ClusterID) && uuidPattern.MatchString(r.NodeID) &&
		member && peer != nil && client != nil && peer.Port() != client.Port()
}

type QuorumCertificateRequests struct {
	Request  QuorumKeyRequest `json:"request"`
	Peer     []byte           `json:"peerCsr"`
	Server   []byte           `json:"serverCsr"`
	Observer []byte           `json:"observerCsr"`
}

func (c QuorumCertificateRequests) ValidFor(request QuorumKeyRequest) bool {
	if c.Request != request || !request.Valid() {
		return false
	}
	_, err := c.certificateTemplates()
	return err == nil
}

func (c QuorumCertificateRequests) certificateTemplates() ([3]*x509.CertificateRequest, error) {
	var out [3]*x509.CertificateRequest
	if !c.Request.Valid() {
		return out, ErrQuorumNodeConfiguration
	}
	peer, client := validatedNodeURL(c.Request.PeerURL), validatedNodeURL(c.Request.ClientURL)
	hosts := [3]string{peer.Hostname(), client.Hostname(), ""}
	seen := make(map[string]bool, len(hosts))
	for i, raw := range [3][]byte{c.Peer, c.Server, c.Observer} {
		if len(raw) == 0 || len(raw) > MaxQuorumCSR/3 {
			return out, ErrQuorumNodeConfiguration
		}
		block, remaining := pem.Decode(raw)
		if block == nil || block.Type != "CERTIFICATE REQUEST" || len(bytes.TrimSpace(remaining)) != 0 {
			return out, ErrQuorumNodeConfiguration
		}
		request, err := x509.ParseCertificateRequest(block.Bytes)
		if err != nil || request.CheckSignature() != nil || request.Subject.CommonName != c.Request.NodeID ||
			!matchQuorumCSRHost(request, hosts[i]) {
			return out, ErrQuorumNodeConfiguration
		}
		key, ok := request.PublicKey.(ed25519.PublicKey)
		if !ok || seen[string(key)] {
			return out, ErrQuorumNodeConfiguration
		}
		seen[string(key)] = true
		out[i] = request
	}
	return out, nil
}

func matchQuorumCSRHost(request *x509.CertificateRequest, host string) bool {
	if len(request.EmailAddresses) != 0 || len(request.URIs) != 0 {
		return false
	}
	if host == "" {
		return len(request.DNSNames) == 0 && len(request.IPAddresses) == 0
	}
	if ip := net.ParseIP(host); ip != nil {
		return len(request.DNSNames) == 0 && len(request.IPAddresses) == 1 && request.IPAddresses[0].Equal(ip)
	}
	return len(request.IPAddresses) == 0 && len(request.DNSNames) == 1 && request.DNSNames[0] == host
}

func newQuorumCSR(nodeID, host string) ([]byte, []byte, error) {
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	defer clear(private)
	template := &x509.CertificateRequest{Subject: pkix.Name{CommonName: nodeID}}
	if ip := net.ParseIP(host); ip != nil {
		template.IPAddresses = []net.IP{ip}
	} else if host != "" {
		template.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, template, private)
	if err != nil {
		return nil, nil, err
	}
	key, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		return nil, nil, err
	}
	defer clear(key)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), nil
}

type quorumCertificateSigner struct {
	ca    *x509.Certificate
	chain []byte
	key   crypto.PrivateKey
}

func quorumSigner(ca, key []byte, now time.Time) (quorumCertificateSigner, error) {
	cert, err := tls.X509KeyPair(ca, key)
	if err != nil {
		return quorumCertificateSigner{}, ErrQuorumNodeConfiguration
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil || !leaf.IsCA || leaf.KeyUsage&x509.KeyUsageCertSign == 0 ||
		now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
		return quorumCertificateSigner{}, ErrQuorumNodeConfiguration
	}
	return quorumCertificateSigner{leaf, ca, cert.PrivateKey}, nil
}

func (s quorumCertificateSigner) issue(request *x509.CertificateRequest, now time.Time,
	usage ...x509.ExtKeyUsage,
) ([]byte, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	serial.SetBit(serial, 127, 1)
	notAfter := now.AddDate(0, 3, 0)
	if s.ca.NotAfter.Before(notAfter) {
		notAfter = s.ca.NotAfter
	}
	cert := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: request.Subject.CommonName},
		NotBefore: now.Add(-time.Minute), NotAfter: notAfter, DNSNames: request.DNSNames, IPAddresses: request.IPAddresses,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: usage, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, cert, s.ca, request.PublicKey, s.key)
	if err != nil {
		return nil, err
	}
	return append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), s.chain...), nil
}

// SignQuorumRequests issues public certificates using two locally held
// authorities. The returned bundle contains no host or authority keys.
func SignQuorumRequests(requests QuorumCertificateRequests, peerCA, peerKey, clientCA, clientKey []byte,
	bind string, etcdClusterID uint64, endpoints []string,
) (QuorumProvisionBundle, error) {
	templates, err := requests.certificateTemplates()
	if err != nil {
		return QuorumProvisionBundle{}, err
	}
	for _, endpoint := range endpoints {
		if u, err := url.Parse(endpoint); err != nil || u.Hostname() == "" || u.Scheme != "https" ||
			u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
			return QuorumProvisionBundle{}, ErrQuorumNodeConfiguration
		}
	}
	r := requests.Request
	now := time.Now().UTC()
	peer, err := quorumSigner(peerCA, peerKey, now)
	if err != nil {
		return QuorumProvisionBundle{}, err
	}
	client, err := quorumSigner(clientCA, clientKey, now)
	if err != nil {
		return QuorumProvisionBundle{}, err
	}
	peerCert, err := peer.issue(templates[0], now, x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth)
	if err != nil {
		return QuorumProvisionBundle{}, err
	}
	serverCert, err := client.issue(templates[1], now, x509.ExtKeyUsageServerAuth)
	if err != nil {
		return QuorumProvisionBundle{}, err
	}
	observerCert, err := client.issue(templates[2], now, x509.ExtKeyUsageClientAuth)
	if err != nil {
		return QuorumProvisionBundle{}, err
	}
	bundle := QuorumProvisionBundle{KeyRequestID: r.ID,
		Node: QuorumNodeBundle{ClusterID: r.ClusterID, NodeID: r.NodeID, State: QuorumJoin, BindAddress: bind,
			PeerURL: r.PeerURL, ClientURL: r.ClientURL, PeerTLS: QuorumTLS{CA: peerCA, Certificate: peerCert},
			ClientTLS: QuorumTLS{CA: clientCA, Certificate: serverCert}},
		Ownership: OwnershipEnrollment{ClusterID: r.ClusterID, NodeID: r.NodeID, EtcdCluster: etcdClusterID,
			Endpoints: endpoints, Certificates: clientCA, Client: observerCert}}
	if !bundle.ValidFor(r.NodeID, r.ClusterID, r.PeerURL) {
		return QuorumProvisionBundle{}, ErrQuorumNodeConfiguration
	}
	return bundle, nil
}
