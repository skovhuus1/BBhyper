package cluster

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/url"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
	"go.uber.org/zap"
)

type OwnershipConnection struct {
	Endpoints  []string
	ClusterID  uint64
	Trust      *x509.CertPool
	ClientCert tls.Certificate
	logger     *zap.Logger
}

// OpenOwnershipStore opens the configured quorum over mutually authenticated
// TLS. Cluster enrollment must provide its own CA and expected etcd identity.
func OpenOwnershipStore(ctx context.Context, config OwnershipConnection) (*OwnershipStore, func() error, error) {
	client, err := newQuorumClient(config)
	if err != nil {
		return nil, nil, err
	}
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// Verify quorum with a linearizable request without reading VM values.
	// Every later operation checks the response cluster identity as well.
	result, err := client.Get(probe, ownershipPrefix, clientv3.WithCountOnly())
	if err != nil {
		_ = client.Close()
		return nil, nil, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if result.Header == nil || result.Header.ClusterId != config.ClusterID {
		_ = client.Close()
		return nil, nil, ErrConsensusIdentity
	}
	return newOwnershipStore(client.KV, config.ClusterID), client.Close, nil
}

func newQuorumClient(config OwnershipConnection) (*clientv3.Client, error) {
	if config.ClusterID == 0 || len(config.Endpoints) == 0 || config.Trust == nil ||
		len(config.ClientCert.Certificate) == 0 || config.ClientCert.PrivateKey == nil {
		return nil, errors.New("cluster quorum requires a cluster ID, endpoints and mutual TLS credentials")
	}
	for _, endpoint := range config.Endpoints {
		parsed, err := url.Parse(endpoint)
		if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil ||
			parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") {
			return nil, errors.New("invalid HTTPS quorum endpoint")
		}
	}
	client, err := clientv3.New(clientv3.Config{
		Endpoints:   config.Endpoints,
		DialTimeout: 4 * time.Second,
		Logger:      config.logger,
		TLS: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: config.Trust,
			Certificates: []tls.Certificate{config.ClientCert}},
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	return client, nil
}
