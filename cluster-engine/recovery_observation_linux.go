//go:build linux

package cluster

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"os"
)

func ObserveHostQuorumRecovery(ctx context.Context, nodeID string) (RecoveryObservation, error) {
	if os.Geteuid() != 0 || !uuidPattern.MatchString(nodeID) {
		return RecoveryObservation{}, ErrQuorumRecoveryVerification
	}
	clusterID, connection, err := loadHostOwnership(hostQuorumObserverDir, "")
	if errors.Is(err, os.ErrNotExist) {
		return RecoveryObservation{State: "unconfigured"}, nil
	}
	if err != nil {
		return RecoveryObservation{}, err
	}
	cert, err := x509.ParseCertificate(connection.ClientCert.Certificate[0])
	if err != nil || cert.Subject.CommonName != nodeID {
		return RecoveryObservation{}, ErrOwnershipConfiguration
	}
	observer, closeObserver, err := OpenOwnershipStore(ctx, connection)
	if err != nil {
		return RecoveryObservation{}, err
	}
	defer closeObserver()
	seal, _, err := observer.recoveryActivationKV(ctx, clusterRecoverySeal(clusterID), 0)
	if err != nil {
		return RecoveryObservation{}, err
	}
	if seal == nil {
		return RecoveryObservation{State: "inactive", ClusterID: clusterID}, nil
	}
	var held QuorumRecoveryHold
	if json.Unmarshal(seal.Value, &held) != nil || held.TargetEtcd != connection.ClusterID || held.ClusterID != clusterID {
		return RecoveryObservation{}, ErrQuorumRecoverySnapshot
	}
	if !held.Complete {
		return RecoveryObservation{State: "importing", ClusterID: clusterID}, nil
	}
	admin, closeAdmin, err := openHostRecoveryStore(ctx, nodeID, clusterID)
	if errors.Is(err, ErrHostMembershipDisabled) {
		return RecoveryObservation{State: "administrator-required", ClusterID: clusterID}, nil
	}
	if err != nil {
		return RecoveryObservation{}, err
	}
	defer closeAdmin()
	report, err := admin.recoveryReadiness(ctx, clusterID)
	if err != nil {
		return RecoveryObservation{}, err
	}
	return observeRecoveryReport(report), nil
}
