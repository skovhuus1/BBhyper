package cluster

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
)

var ErrQuorumNodeConfiguration = errors.New("quorum node configuration does not match the host, TLS identity or authorized membership")

const (
	QuorumBootstrap     = "new"
	QuorumJoin          = "existing"
	MaxQuorumNodeBundle = 700 << 10
)

var quorumPeerName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

type QuorumPeer struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type QuorumTLS struct {
	CA          []byte `json:"ca"`
	Certificate []byte `json:"certificate"`
	Key         []byte `json:"key"`
}

// QuorumNodeBundle is supplied locally using the host's private enrollment
// channel. It carries server identities and the intended node placement.
type QuorumNodeBundle struct {
	ClusterID    string       `json:"clusterId"`
	NodeID       string       `json:"nodeId"`
	State        string       `json:"state"`
	BindAddress  string       `json:"bindAddress"`
	PeerURL      string       `json:"peerUrl"`
	ClientURL    string       `json:"clientUrl"`
	InitialPeers []QuorumPeer `json:"initialPeers,omitempty"`
	PeerTLS      QuorumTLS    `json:"peerTls"`
	ClientTLS    QuorumTLS    `json:"clientTls"`
}

func validateNodeBundle(bundle QuorumNodeBundle, nodeID string) error {
	if !validNodePlacement(bundle, nodeID) {
		return ErrQuorumNodeConfiguration
	}
	peer := validatedNodeURL(bundle.PeerURL)
	client := validatedNodeURL(bundle.ClientURL)
	if err := verifyNodeTLS(bundle.PeerTLS, peer.Hostname(), x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth); err != nil {
		return err
	}
	return verifyNodeTLS(bundle.ClientTLS, client.Hostname(), x509.ExtKeyUsageServerAuth)
}

func validNodePlacement(bundle QuorumNodeBundle, nodeID string) bool {
	address, err := netip.ParseAddr(bundle.BindAddress)
	if !uuidPattern.MatchString(bundle.ClusterID) || !uuidPattern.MatchString(bundle.NodeID) || bundle.NodeID != nodeID ||
		err != nil || address.IsUnspecified() || address.IsMulticast() || address.Zone() != "" ||
		(bundle.State != QuorumBootstrap && bundle.State != QuorumJoin) ||
		(bundle.State == QuorumJoin && len(bundle.InitialPeers) != 0) {
		return false
	}
	peer := validatedNodeURL(bundle.PeerURL)
	client := validatedNodeURL(bundle.ClientURL)
	return peer != nil && client != nil && peer.Port() != client.Port() &&
		(bundle.State != QuorumBootstrap || validQuorumPeers(bundle.InitialPeers, bundle.NodeID, bundle.PeerURL))
}

func validatedNodeURL(raw string) *url.URL {
	if raw == "" || raw != normalizedPeerURL(raw) {
		return nil
	}
	uri, _ := url.Parse(raw)
	port, _ := strconv.Atoi(uri.Port())
	if port < 1024 {
		return nil
	}
	return uri
}

func validQuorumPeers(peers []QuorumPeer, nodeID, nodePeer string) bool {
	mapped := make(map[string]bool)
	named := false
	for _, peer := range peers {
		if !quorumPeerName.MatchString(peer.Name) || validatedNodeURL(peer.URL) == nil || mapped[peer.URL] {
			return false
		}
		mapped[peer.URL] = true
		if peer.Name == nodeID {
			if peer.URL != nodePeer {
				return false
			}
			named = true
		}
	}
	return named
}

func verifyNodeTLS(material QuorumTLS, host string, usages ...x509.ExtKeyUsage) error {
	const maxPEM = 64 << 10
	if len(material.CA) > maxPEM || len(material.Certificate) > maxPEM || len(material.Key) > maxPEM {
		return ErrQuorumNodeConfiguration
	}
	trust := x509.NewCertPool()
	cert, err := tls.X509KeyPair(material.Certificate, material.Key)
	if err != nil || !trust.AppendCertsFromPEM(material.CA) {
		return ErrQuorumNodeConfiguration
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil || leaf.VerifyHostname(host) != nil {
		return ErrQuorumNodeConfiguration
	}
	chain := x509.NewCertPool()
	for _, raw := range cert.Certificate[1:] {
		intermediate, err := x509.ParseCertificate(raw)
		if err != nil {
			return ErrQuorumNodeConfiguration
		}
		chain.AddCert(intermediate)
	}
	for _, usage := range usages {
		if !slices.Contains(leaf.ExtKeyUsage, usage) {
			return ErrQuorumNodeConfiguration
		}
		if _, err := leaf.Verify(x509.VerifyOptions{Roots: trust, Intermediates: chain, KeyUsages: []x509.ExtKeyUsage{usage}}); err != nil {
			return ErrQuorumNodeConfiguration
		}
	}
	return nil
}

func listenQuorumURL(bindAddress, advertised string) string {
	u, _ := url.Parse(advertised)
	return "https://" + net.JoinHostPort(bindAddress, u.Port())
}
