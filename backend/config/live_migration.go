package config

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"virtualization-platform/cluster-engine"
)

type MigrationQuorum struct {
	Scope      cluster.LiveMigrationQuorumScope
	Connection cluster.OwnershipConnection
}

func migrationQuorumSettings() (*MigrationQuorum, error) {
	raw, err := readSecret("BBHYPER_LIVE_MIGRATION_QUORUM", false)
	if err != nil || raw == "" {
		return nil, err
	}
	invalid := errors.New("invalid BBHYPER_LIVE_MIGRATION_QUORUM credential")
	if len(raw) > 256<<10 {
		return nil, invalid
	}
	var bundle struct {
		cluster.LiveMigrationQuorumScope
		EtcdClusterID uint64   `json:"etcdClusterId"`
		Endpoints     []string `json:"endpoints"`
		CA            string   `json:"ca"`
		Certificate   string   `json:"certificate"`
		Key           string   `json:"key"`
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&bundle); err != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, invalid
	}
	trust := x509.NewCertPool()
	if !trust.AppendCertsFromPEM([]byte(bundle.CA)) {
		return nil, invalid
	}
	key := []byte(bundle.Key)
	defer clear(key)
	identity, err := tls.X509KeyPair([]byte(bundle.Certificate), key)
	if err != nil {
		return nil, invalid
	}
	connection := cluster.OwnershipConnection{Endpoints: bundle.Endpoints, ClusterID: bundle.EtcdClusterID, Trust: trust, ClientCert: identity}
	if !bundle.LiveMigrationQuorumScope.ValidConnection(connection) {
		return nil, invalid
	}
	return &MigrationQuorum{Scope: bundle.LiveMigrationQuorumScope, Connection: connection}, nil
}
