//go:build linux

package agent

import (
	"context"
	"errors"
	"log/slog"
	"os"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
)

func (l Linux) QuorumRecovery(ctx context.Context, id string, _ struct{}) (cluster.RecoveryObservation, error) {
	report, err := cluster.ObserveHostQuorumRecovery(ctx, id)
	if err != nil {
		slog.Warn("Cannot read quorum recovery", "error", err)
		return cluster.RecoveryObservation{}, VMError{"quorum_recovery_unavailable"}
	}
	if !report.Valid() {
		return cluster.RecoveryObservation{}, VMError{"quorum_recovery_unavailable"}
	}
	return report, nil
}

func (l Linux) VerifyQuorumRecovery(ctx context.Context, id string, request RecoveryVerificationRequest) (RecoveryVerificationReceipt, error) {
	var result RecoveryVerificationReceipt
	if !request.Valid() {
		return result, VMError{"invalid_quorum_recovery"}
	}
	receipt, err := compute.VerifyRecoveredVMForAgent(ctx, request.VMID, request.ClusterID, id)
	switch {
	case err == nil:
		if receipt.Writer.Owner.NodeID != id || receipt.Writer.VM.ID != request.VMID ||
			receipt.Writer.VM.ClusterID != request.ClusterID || receipt.VerifiedAt.IsZero() {
			return result, VMError{"quorum_recovery_unavailable"}
		}
		return RecoveryVerificationReceipt{ClusterID: request.ClusterID, VMID: request.VMID, VerifiedAt: receipt.VerifiedAt}, nil
	case errors.Is(err, cluster.ErrQuorumRecoveryFinalizing):
		return result, VMError{"quorum_recovery_finalizing"}
	case errors.Is(err, cluster.ErrQuorumRecoveryVerification), errors.Is(err, cluster.ErrOwnershipConflict):
		return result, VMError{"quorum_recovery_writer_changed"}
	case errors.Is(err, cluster.ErrRecoveryDiskUnconfirmed), errors.Is(err, compute.ErrVMStateLayout):
		return result, VMError{"quorum_recovery_disk_unconfirmed"}
	case errors.Is(err, cluster.ErrHostMembershipDisabled):
		return result, VMError{"quorum_recovery_administrator_required"}
	case errors.Is(err, os.ErrNotExist), errors.Is(err, compute.ErrVMRetired):
		return result, VMError{"quorum_recovery_vm_unavailable"}
	default:
		slog.Warn("Cannot verify recovered VM", "error", err)
		return result, VMError{"quorum_recovery_unavailable"}
	}
}
