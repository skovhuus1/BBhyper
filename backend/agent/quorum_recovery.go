package agent

import (
	"context"
	"net/http"
	"time"

	"virtualization-platform/cluster-engine"
)

type RecoveryVerificationRequest struct {
	ClusterID string `json:"clusterId"`
	VMID      string `json:"vmId"`
}

func (r RecoveryVerificationRequest) Valid() bool {
	return ValidID(r.ClusterID) && ValidID(r.VMID)
}

type RecoveryVerificationReceipt struct {
	ClusterID  string    `json:"clusterId"`
	VMID       string    `json:"vmId"`
	VerifiedAt time.Time `json:"verifiedAt"`
}

func (r RecoveryVerificationReceipt) validFor(request RecoveryVerificationRequest) bool {
	return r.ClusterID == request.ClusterID && r.VMID == request.VMID && !r.VerifiedAt.IsZero()
}

func quorumRecoveryHandler[Input, Output any](agentID string,
	operation func(context.Context, string, Input) (Output, error),
	valid func(Input) bool, limit time.Duration) http.HandlerFunc {
	handler := timedOperationHandler(agentID, make(chan struct{}, 1), "invalid_quorum_recovery",
		operation, func(id string, input Input) bool { return id == agentID && valid(input) }, limit)
	return func(w http.ResponseWriter, r *http.Request) {
		if !verifiedControllerTLS(r) {
			writeVM(w, http.StatusForbidden, VMError{"quorum_recovery_denied"})
			return
		}
		handler(w, r)
	}
}

func (c *Client) QuorumRecovery(ctx context.Context, agentID string) (cluster.RecoveryObservation, error) {
	var report cluster.RecoveryObservation
	if !ValidID(agentID) {
		return report, ErrProtocol
	}
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	if err := c.jsonOperationLimit(ctx, agentID, "/v1/quorum-recovery/"+agentID, struct{}{}, &report, 8<<20); err != nil {
		return cluster.RecoveryObservation{}, err
	}
	if !report.Valid() {
		return cluster.RecoveryObservation{}, ErrProtocol
	}
	return report, nil
}

func (c *Client) VerifyQuorumRecovery(ctx context.Context, agentID string, request RecoveryVerificationRequest) (RecoveryVerificationReceipt, error) {
	var receipt RecoveryVerificationReceipt
	if !ValidID(agentID) || !request.Valid() {
		return receipt, ErrProtocol
	}
	ctx, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	if err := c.jsonOperation(ctx, agentID, "/v1/quorum-recovery/"+agentID+"/verify", request, &receipt); err != nil {
		return RecoveryVerificationReceipt{}, err
	}
	if !receipt.validFor(request) {
		return RecoveryVerificationReceipt{}, ErrProtocol
	}
	return receipt, nil
}
