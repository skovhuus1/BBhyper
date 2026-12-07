package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

var ErrRecoveryRestartUnconfirmed = errors.New("quorum recovery needs a stopped VM, a matching restart hold and a fresh isolation receipt on the new boot")

type RecoveryRestart struct {
	ID               string `json:"operationId"`
	From             Claim  `json:"from"`
	DefinitionSHA256 string `json:"definitionSha256"`
	IsolationReceipt string `json:"isolationReceiptId,omitempty"`
}

func (restart RecoveryRestart) valid(completed bool) bool {
	return uuidPattern.MatchString(restart.ID) && restart.From.Valid() && restart.From.Generation < math.MaxUint64 &&
		validRecoveryDigest(restart.DefinitionSHA256) &&
		(!completed && restart.IsolationReceipt == "" || completed && uuidPattern.MatchString(restart.IsolationReceipt))
}

func (restart RecoveryRestart) next(node NodeBoot) Claim {
	return Claim{VM: restart.From.VM, Owner: node, Generation: restart.From.Generation + 1}
}

type RecoveryRestartRequest struct {
	Expected         Claim
	Node             NodeBoot
	Operation        string
	DefinitionSHA256 string
	Disk             RecoveryDisk
	IsolationReceipt string
}

type RecoveryRestartPhase string

const (
	RecoveryRestartPrepare RecoveryRestartPhase = "prepare"
	RecoveryRestartCancel  RecoveryRestartPhase = "cancel"
	RecoveryRestartResume  RecoveryRestartPhase = "resume"
)

func (request RecoveryRestartRequest) valid(phase RecoveryRestartPhase) bool {
	if !request.Expected.Valid() || !request.Node.valid() || !uuidPattern.MatchString(request.Operation) ||
		request.Expected.Owner.NodeID != request.Node.NodeID || !validRecoveryDigest(request.DefinitionSHA256) || !request.Disk.valid() {
		return false
	}
	switch phase {
	case RecoveryRestartPrepare, RecoveryRestartCancel:
		return request.Expected.Owner == request.Node && request.IsolationReceipt == ""
	case RecoveryRestartResume:
		return uuidPattern.MatchString(request.IsolationReceipt)
	default:
		return false
	}
}

// A restart hold removes the old boot's authorization before the host reboots.
// Its successor must use the same enrolled node, untouched VM configuration
// and original disk. A renewed heartbeat alone cannot release a writer.
func (s *OwnershipStore) recoverRestart(ctx context.Context, phase RecoveryRestartPhase, request RecoveryRestartRequest, apply bool,
	verify func(context.Context, []RecoveryWriter) error) (RecoveryActivation, error) {
	if !request.valid(phase) || phase == RecoveryRestartResume && apply && verify == nil {
		return RecoveryActivation{}, ErrRecoveryRestartUnconfirmed
	}
	state, err := s.recoveryActivationState(ctx, request.Expected.VM)
	if err != nil {
		return RecoveryActivation{}, err
	}
	if state.seal.Finalizing != "" {
		return RecoveryActivation{}, ErrQuorumRecoveryFinalizing
	}
	if state.writer == nil {
		return RecoveryActivation{}, ErrOwnershipRecoveryHeld
	}
	current := *state.writer
	if current.Disk != request.Disk {
		return RecoveryActivation{}, ErrRecoveryDiskUnconfirmed
	}
	expected := RecoveryRestart{ID: request.Operation, From: request.Expected, DefinitionSHA256: request.DefinitionSHA256}
	next := current
	var receiptGuard []clientv3.Cmp
	switch phase {
	case RecoveryRestartPrepare:
		if current.Claim != request.Expected || current.LastRestart.ID == request.Operation || current.CancelledRestartID == request.Operation || !expected.valid(false) ||
			current.RestartHold != (RecoveryRestart{}) && current.RestartHold != expected {
			return RecoveryActivation{}, ErrRecoveryRestartUnconfirmed
		}
		next.RestartHold = expected
	case RecoveryRestartCancel:
		if current.Claim != request.Expected {
			return RecoveryActivation{}, ErrRecoveryRestartUnconfirmed
		}
		if current.RestartHold == (RecoveryRestart{}) && current.CancelledRestartID == request.Operation {
			return current, nil
		}
		if current.RestartHold != expected {
			return RecoveryActivation{}, ErrRecoveryRestartUnconfirmed
		}
		next.CancelledRestartID = request.Operation
		next.RestartHold = RecoveryRestart{}
	case RecoveryRestartResume:
		completed := current.LastRestart
		if completed.ID == request.Operation && completed.IsolationReceipt == request.IsolationReceipt &&
			completed.DefinitionSHA256 == request.DefinitionSHA256 && current.Claim.Owner == request.Node &&
			(request.Expected == completed.From || request.Expected == current.Claim) && current.RestartHold == (RecoveryRestart{}) {
			return current, nil
		}
		if current.Claim != request.Expected || current.Claim.Owner == request.Node ||
			current.RestartHold != expected || !expected.valid(false) {
			return RecoveryActivation{}, ErrRecoveryRestartUnconfirmed
		}
		receiptKey := recoveryIsolationPrefix + request.Expected.VM.ClusterID + "/" + request.IsolationReceipt
		record, _, err := s.recoveryActivationKV(ctx, receiptKey, state.revision)
		if err != nil {
			return RecoveryActivation{}, err
		}
		if record == nil {
			return RecoveryActivation{}, ErrQuorumRecoveryIsolation
		}
		receipt, err := activationIsolationReceipt(record.Value, request.IsolationReceipt, request.Node, state.seal, recoveryIsolationTarget{}, time.Now())
		if err != nil {
			return RecoveryActivation{}, err
		}
		if apply {
			if err := verify(ctx, receipt.Inventory.RetiredWriters); err != nil {
				return RecoveryActivation{}, err
			}
			if !time.Now().Before(receipt.ExpiresAt) {
				return RecoveryActivation{}, ErrQuorumRecoveryIsolation
			}
		}
		receiptGuard = append(receiptGuard, clientv3.Compare(clientv3.ModRevision(receiptKey), "=", record.ModRevision))
		expected.IsolationReceipt = request.IsolationReceipt
		next.Claim = expected.next(request.Node)
		next.LastRestart = expected
		next.RestartHold = RecoveryRestart{}
	}
	if next.equal(current) {
		return next, nil
	}
	// Older binaries must reject the entire record. Ignoring an unknown hold
	// field on a V1 record would let the old boot start while suspended.
	next.Version = max(next.Version, 2)
	if !apply {
		return next, nil
	}
	value, err := json.Marshal(next)
	if err != nil {
		return RecoveryActivation{}, err
	}
	sealKey, archiveKey, writerKey := string(state.sealRecord.Key), string(state.archiveKV.Key), string(state.writerKV.Key)
	checks := []clientv3.Cmp{
		clientv3.Compare(clientv3.ModRevision(sealKey), "=", state.sealRecord.ModRevision),
		clientv3.Compare(clientv3.ModRevision(archiveKey), "=", state.archiveKV.ModRevision),
		clientv3.Compare(clientv3.ModRevision(writerKey), "=", state.writerKV.ModRevision),
	}
	result, err := s.recoveryTxn(ctx, append(checks, receiptGuard...), []clientv3.Op{clientv3.OpPut(writerKey, string(value))},
		[]clientv3.Op{clientv3.OpGet(sealKey), clientv3.OpGet(archiveKey), clientv3.OpGet(writerKey)})
	if err != nil {
		return RecoveryActivation{}, err
	}
	if !result.Succeeded && (!recoveryTxnValueEquals(result, 0, state.sealRecord.Value) ||
		!recoveryTxnValueEquals(result, 1, state.archiveKV.Value) || !recoveryTxnValueEquals(result, 2, value)) {
		return RecoveryActivation{}, ErrOwnershipConflict
	}
	return next, nil
}
