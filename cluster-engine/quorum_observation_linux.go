//go:build linux

package cluster

import (
	"context"
	"crypto/x509"
	"errors"
	"os"
	"time"
)

func ObserveLocalQuorum(ctx context.Context, nodeID string) QuorumObservation {
	result := observeHostQuorum(ctx, hostQuorumObserverDir, nodeID)
	if result.State == QuorumConfirmed {
		_, err := hostQuorumManagement(hostQuorumObserverDir, hostQuorumAdminDir, nodeID, result.ClusterID)
		result.Manageable = err == nil
	}
	return result
}

func observeHostQuorum(ctx context.Context, directory, nodeID string) QuorumObservation {
	if _, err := os.Lstat(directory); errors.Is(err, os.ErrNotExist) {
		return QuorumObservation{State: QuorumUnconfigured, ObservedAt: time.Now().UTC()}
	}
	clusterID, connection, err := loadHostOwnership(directory, "")
	if err != nil || connection.ClusterID == 0 || len(connection.Endpoints) == 0 {
		return QuorumObservation{State: QuorumConfigurationError, ObservedAt: time.Now().UTC()}
	}
	cert, err := x509.ParseCertificate(connection.ClientCert.Certificate[0])
	if err != nil || !uuidPattern.MatchString(nodeID) || cert.Subject.CommonName != nodeID {
		return QuorumObservation{State: QuorumConfigurationError, ObservedAt: time.Now().UTC()}
	}
	return observeOwnershipQuorum(ctx, clusterID, connection)
}
