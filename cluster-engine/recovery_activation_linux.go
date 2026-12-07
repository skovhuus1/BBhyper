//go:build linux

package cluster

import (
	"context"
	"os"
)

func AuthorizeRecoveredNodeClaim(ctx context.Context, directory string, node NodeBoot, claim Claim) (RecoveryActivation, error) {
	if !claim.Valid() || claim.Owner != node {
		return RecoveryActivation{}, ErrOwnershipConflict
	}
	config, err := readHostOwnership(directory, claim.VM.ClusterID)
	if err != nil {
		return RecoveryActivation{}, err
	}
	store, closeStore, err := OpenOwnershipStore(ctx, config)
	if err != nil {
		return RecoveryActivation{}, err
	}
	defer closeStore()
	return store.authorizeRecoveredWriter(ctx, claim)
}

// RecoverHostWriter installs a per-VM writer in the separate quorum. The
// caller must validate the pinned original disk before asking to apply it.
func RecoverHostWriter(ctx context.Context, request RecoveryActivationRequest, fencingDir string, apply bool) (RecoveryActivation, error) {
	if os.Geteuid() != 0 || !request.valid() {
		return RecoveryActivation{}, ErrOwnershipConflict
	}
	clusterID := request.Previous.VM.ClusterID
	config, err := hostQuorumManagement(hostQuorumObserverDir, hostQuorumAdminDir, request.Destination.NodeID, clusterID)
	if err != nil {
		return RecoveryActivation{}, err
	}
	client, err := openRecoveryQuorumAdmin(ctx, config)
	if err != nil {
		return RecoveryActivation{}, err
	}
	defer client.Close()
	store := newOwnershipStore(client.KV, config.ClusterID)
	return store.recoverWriter(ctx, request, apply, func(scope context.Context, writers []RecoveryWriter) error {
		return verifyRetiredWriters(scope, fencingDir, clusterID, writers)
	})
}
