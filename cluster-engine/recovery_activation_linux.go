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
	store, closeStore, err := openHostRecoveryStore(ctx, request.Destination.NodeID, clusterID)
	if err != nil {
		return RecoveryActivation{}, err
	}
	defer closeStore()
	return store.recoverWriter(ctx, request, apply, func(scope context.Context, writers []RecoveryWriter) error {
		return verifyRetiredWriters(scope, fencingDir, clusterID, writers)
	})
}

func RestartHostRecoveryWriter(ctx context.Context, phase RecoveryRestartPhase, request RecoveryRestartRequest, fencingDir string, apply bool) (RecoveryActivation, error) {
	if os.Geteuid() != 0 || !request.valid(phase) {
		return RecoveryActivation{}, ErrRecoveryRestartUnconfirmed
	}
	clusterID := request.Expected.VM.ClusterID
	store, closeStore, err := openHostRecoveryStore(ctx, request.Node.NodeID, clusterID)
	if err != nil {
		return RecoveryActivation{}, err
	}
	defer closeStore()
	return store.recoverRestart(ctx, phase, request, apply, func(scope context.Context, writers []RecoveryWriter) error {
		return verifyRetiredWriters(scope, fencingDir, clusterID, writers)
	})
}

// VerifyRecoveredHostVM publishes evidence only from the registered physical
// writer's current boot. Compute keeps the original disk open across the write.
func VerifyRecoveredHostVM(ctx context.Context, node NodeBoot, request RecoveryVMVerification) (RecoveryVMEvidence, error) {
	if os.Geteuid() != 0 || !node.valid() || request.Writer.Owner != node || !request.Writer.Valid() {
		return RecoveryVMEvidence{}, ErrQuorumRecoveryVerification
	}
	store, closeStore, err := openHostRecoveryStore(ctx, node.NodeID, request.Writer.VM.ClusterID)
	if err != nil {
		return RecoveryVMEvidence{}, err
	}
	defer closeStore()
	return store.verifyRecoveryVM(ctx, request)
}

func ReadHostRecoveryReadiness(ctx context.Context, node NodeBoot, clusterID string) (RecoveryReadiness, error) {
	if os.Geteuid() != 0 || !node.valid() || !uuidPattern.MatchString(clusterID) {
		return RecoveryReadiness{}, ErrQuorumRecoveryVerification
	}
	store, closeStore, err := openHostRecoveryStore(ctx, node.NodeID, clusterID)
	if err != nil {
		return RecoveryReadiness{}, err
	}
	defer closeStore()
	return store.recoveryReadiness(ctx, clusterID)
}

func FinalizeHostQuorumRecovery(ctx context.Context, node NodeBoot, clusterID, operation, receipt, fencingDir string, apply bool) (RecoveryFinalization, error) {
	if os.Geteuid() != 0 || !node.valid() || !uuidPattern.MatchString(clusterID) {
		return RecoveryFinalization{}, ErrQuorumRecoveryFinalizing
	}
	store, closeStore, err := openHostRecoveryStore(ctx, node.NodeID, clusterID)
	if err != nil {
		return RecoveryFinalization{}, err
	}
	defer closeStore()
	return store.finalizeRecovery(ctx, clusterID, node, operation, receipt, apply, func(scope context.Context, writers []RecoveryWriter) error {
		return verifyRetiredWriters(scope, fencingDir, clusterID, writers)
	})
}

func openHostRecoveryStore(ctx context.Context, nodeID, clusterID string) (*OwnershipStore, func() error, error) {
	config, err := hostQuorumManagement(hostQuorumObserverDir, hostQuorumAdminDir, nodeID, clusterID)
	if err != nil {
		return nil, nil, err
	}
	client, err := openRecoveryQuorumAdmin(ctx, config)
	if err != nil {
		return nil, nil, err
	}
	return newOwnershipStore(client.KV, config.ClusterID), client.Close, nil
}
