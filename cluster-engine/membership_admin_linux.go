//go:build linux

package cluster

import (
	"context"
	"crypto/x509"
	"errors"
	"os"
)

const hostQuorumAdminDir = "/etc/bbhyper/quorum-admin"
const hostQuorumObserverDir = "/etc/bbhyper/ownership"

func GrantHostLiveMigrationQuorum(ctx context.Context, scope LiveMigrationQuorumScope) error {
	if os.Geteuid() != 0 || !scope.Valid() {
		return ErrLiveMigrationAuthority
	}
	config, err := readHostOwnership(hostQuorumAdminDir, scope.ClusterID)
	if err != nil {
		return err
	}
	return GrantLiveMigrationQuorum(ctx, scope, config)
}

func OpenHostMembership(ctx context.Context, clusterID string) (*MembershipController, func() error, error) {
	if os.Geteuid() != 0 {
		return nil, nil, errors.New("quorum membership administration requires root")
	}
	config, err := readHostOwnership(hostQuorumAdminDir, clusterID)
	if err != nil {
		return nil, nil, err
	}
	return OpenMembershipController(ctx, clusterID, config)
}

func hostQuorumManagement(observerDirectory, administratorDirectory, nodeID, clusterID string) (OwnershipConnection, error) {
	local, err := readHostOwnership(observerDirectory, clusterID)
	if err != nil {
		return OwnershipConnection{}, ErrHostMembershipDisabled
	}
	cert, err := x509.ParseCertificate(local.ClientCert.Certificate[0])
	if err != nil || cert.Subject.CommonName != nodeID {
		return OwnershipConnection{}, ErrHostMembershipDisabled
	}
	admin, err := readHostOwnership(administratorDirectory, clusterID)
	if err != nil || local.ClusterID == 0 || admin.ClusterID != local.ClusterID || len(admin.Endpoints) == 0 {
		return OwnershipConnection{}, ErrHostMembershipDisabled
	}
	return admin, nil
}

// ChangeHostMembership keeps the administrative key on the selected enrolled
// host and binds it to the same Raft identity used by the local observer.
func ChangeHostMembership(ctx context.Context, nodeID string, request MembershipRequest, recoverOnly bool) (MembershipReceipt, error) {
	if os.Geteuid() != 0 || !uuidPattern.MatchString(nodeID) || !request.Valid() {
		return MembershipReceipt{}, ErrHostMembershipDisabled
	}
	config, err := hostQuorumManagement(hostQuorumObserverDir, hostQuorumAdminDir, nodeID, request.ClusterID)
	if err != nil {
		return MembershipReceipt{}, err
	}
	controller, closeController, err := OpenMembershipController(ctx, request.ClusterID, config)
	if err != nil {
		return MembershipReceipt{}, err
	}
	defer closeController()
	if recoverOnly {
		return controller.Recover(ctx, request.MembershipAction)
	}
	return controller.Change(ctx, request.MembershipAction)
}
