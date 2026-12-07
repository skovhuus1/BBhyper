//go:build !linux

package agent

import (
	"context"

	"virtualization-platform/cluster-engine"
)

func (l Linux) QuorumRecovery(context.Context, string, struct{}) (cluster.RecoveryObservation, error) {
	return cluster.RecoveryObservation{}, VMError{"quorum_recovery_unsupported"}
}

func (l Linux) VerifyQuorumRecovery(context.Context, string, RecoveryVerificationRequest) (RecoveryVerificationReceipt, error) {
	return RecoveryVerificationReceipt{}, VMError{"quorum_recovery_unsupported"}
}
