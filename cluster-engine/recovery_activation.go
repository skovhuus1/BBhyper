package cluster

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"time"

	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
	"virtualization-platform/storage-engine"
)

const recoveredWriterPath = "_recovered/"

var ErrRecoveryDiskUnconfirmed = errors.New("quorum recovery requires the original validated system disk")

type RecoveryDisk struct {
	Volume            storage.VMVolumeRef `json:"volume,omitzero"`
	LocalDiskIdentity string              `json:"localDiskIdentity,omitempty"`
}

func (d RecoveryDisk) valid() bool {
	if d.Volume != (storage.VMVolumeRef{}) {
		return d.Volume.Valid() && d.LocalDiskIdentity == ""
	}
	return validRecoveryDigest(d.LocalDiskIdentity)
}

type RecoveryActivationRequest struct {
	Previous        Claim
	Destination     NodeBoot
	ReceiptID       string
	VMArchiveSHA256 string
	Disk            RecoveryDisk
}

func (r RecoveryActivationRequest) Claim() Claim {
	return Claim{VM: r.Previous.VM, Owner: r.Destination, Generation: r.Previous.Generation + 1}
}

func (r RecoveryActivationRequest) valid() bool {
	return r.Previous.Valid() && r.Previous.Generation < math.MaxUint64 &&
		r.Destination.valid() && r.Destination.NodeID != r.Previous.Owner.NodeID &&
		uuidPattern.MatchString(r.ReceiptID) && validRecoveryDigest(r.VMArchiveSHA256) && r.Disk.valid()
}

func validRecoveryDigest(value string) bool {
	raw, err := hex.DecodeString(value)
	return err == nil && len(raw) == sha256.Size && hex.EncodeToString(raw) == value
}

type RecoveryActivation struct {
	Version            int              `json:"version"`
	RecoveryArchive    string           `json:"recoveryArchiveSha256"`
	EtcdClusterID      uint64           `json:"etcdClusterId,string"`
	Previous           Claim            `json:"previous"`
	Claim              Claim            `json:"claim"`
	ReceiptID          string           `json:"isolationReceiptId"`
	VMArchiveSHA256    string           `json:"vmArchiveSha256"`
	Disk               RecoveryDisk     `json:"disk"`
	RestartHold        RecoveryRestart  `json:"restartHold,omitzero"`
	LastRestart        RecoveryRestart  `json:"lastRestart,omitzero"`
	CancelledRestartID string           `json:"cancelledRestartId,omitempty"`
	LastTakeover       RecoveryTakeover `json:"lastTakeover,omitzero"`
	RetiredWriters     []string         `json:"retiredWriters,omitempty"`
}

type RecoveryTakeover struct {
	Previous        Claim    `json:"previous"`
	Destination     NodeBoot `json:"destination"`
	ReceiptID       string   `json:"isolationReceiptId"`
	VMArchiveSHA256 string   `json:"vmArchiveSha256"`
}

func (writer RecoveryActivation) equal(other RecoveryActivation) bool {
	return reflect.DeepEqual(writer, other)
}

func (writer RecoveryActivation) request() RecoveryActivationRequest {
	if writer.LastTakeover != (RecoveryTakeover{}) {
		move := writer.LastTakeover
		return RecoveryActivationRequest{Previous: move.Previous, Destination: move.Destination, ReceiptID: move.ReceiptID,
			VMArchiveSHA256: move.VMArchiveSHA256, Disk: writer.Disk}
	}
	return writer.initialRequest()
}

func (writer RecoveryActivation) initialRequest() RecoveryActivationRequest {
	return RecoveryActivationRequest{
		Previous: writer.Previous, Destination: writer.Claim.Owner,
		ReceiptID: writer.ReceiptID, VMArchiveSHA256: writer.VMArchiveSHA256, Disk: writer.Disk,
	}
}

func (writer RecoveryActivation) valid(vm VM, seal QuorumRecoveryHold) bool {
	request := writer.request()
	return writer.initialRequest().valid() && request.valid() && writer.validHistory(request.Claim()) &&
		writer.Claim.VM == vm && recoveredSealValid(seal, vm.ClusterID, writer.EtcdClusterID) &&
		writer.RecoveryArchive == seal.ArchiveSHA256
}

func (writer RecoveryActivation) validHistory(initial Claim) bool {
	switch writer.Version {
	case 1, 2:
		if writer.LastTakeover != (RecoveryTakeover{}) || len(writer.RetiredWriters) != 0 {
			return false
		}
	case 3:
		move := writer.LastTakeover
		if move == (RecoveryTakeover{}) || move.Previous.VM != writer.Previous.VM ||
			move.Previous.Generation <= writer.Previous.Generation || !validPriorWriters(writer.RetiredWriters) ||
			!slices.Contains(writer.RetiredWriters, move.Previous.Owner.NodeID) ||
			slices.Contains(writer.RetiredWriters, initial.Owner.NodeID) {
			return false
		}
	default:
		return false
	}
	if writer.Version == 1 {
		return writer.Claim == initial && writer.RestartHold == (RecoveryRestart{}) &&
			writer.LastRestart == (RecoveryRestart{}) && writer.CancelledRestartID == ""
	}
	if writer.LastRestart == (RecoveryRestart{}) {
		if writer.Claim != initial {
			return false
		}
	} else if !writer.LastRestart.valid(true) || writer.LastRestart.From.Generation < initial.Generation ||
		writer.LastRestart.From.Owner.NodeID != initial.Owner.NodeID || writer.LastRestart.From.Owner == writer.Claim.Owner ||
		writer.LastRestart.next(writer.Claim.Owner) != writer.Claim {
		return false
	}
	if writer.CancelledRestartID != "" && (!uuidPattern.MatchString(writer.CancelledRestartID) || writer.CancelledRestartID == writer.LastRestart.ID) {
		return false
	}
	return writer.RestartHold == (RecoveryRestart{}) ||
		writer.RestartHold.valid(false) && writer.RestartHold.From == writer.Claim &&
			writer.RestartHold.ID != writer.LastRestart.ID && writer.RestartHold.ID != writer.CancelledRestartID
}

func recoveredSealValid(seal QuorumRecoveryHold, clusterID string, etcdID uint64) bool {
	validVersion := seal.Version == 1 && seal.Finalizing == "" || seal.Version == 2 && uuidPattern.MatchString(seal.Finalizing)
	return validVersion && seal.Complete && seal.ClusterID == clusterID &&
		seal.TargetEtcd != 0 && seal.TargetEtcd == etcdID && seal.SourceEtcd != 0 &&
		seal.SourceEtcd != etcdID && validRecoveryDigest(seal.ArchiveSHA256)
}

func recoveredWriterKey(vm VM) string {
	return ownershipPrefix + vm.ClusterID + "/" + recoveredWriterPath + vm.ID
}

type recoveryActivationState struct {
	seal       QuorumRecoveryHold
	sealRecord *mvccpb.KeyValue
	archived   clusterRecoveryRecord
	archiveKV  *mvccpb.KeyValue
	writer     *RecoveryActivation
	writerKV   *mvccpb.KeyValue
	revision   int64
}

// Read the seal, historical ownership and any recovered owner at one revision.
// These are separate retriable range reads rather than a mutable transaction.
func (s *OwnershipStore) recoveryActivationState(ctx context.Context, vm VM) (recoveryActivationState, error) {
	seal, revision, err := s.recoveryActivationKV(ctx, clusterRecoverySeal(vm.ClusterID), 0)
	if err != nil {
		return recoveryActivationState{}, err
	}
	state := recoveryActivationState{sealRecord: seal, revision: revision}
	if seal == nil || json.Unmarshal(seal.Value, &state.seal) != nil || !recoveredSealValid(state.seal, vm.ClusterID, s.clusterID) {
		return recoveryActivationState{}, ErrOwnershipRecoveryHeld
	}
	if state.seal.Finalizing != "" {
		state.archiveKV, _, err = s.recoveryActivationKV(ctx, recoveryOriginalKey(vm), revision)
		if err != nil {
			return recoveryActivationState{}, err
		}
	}
	if state.archiveKV != nil {
		original, err := decodeRecoveryOriginal(state.archiveKV, vm)
		if err != nil {
			return recoveryActivationState{}, err
		}
		state.archived = original.Record
	} else {
		state.archiveKV, _, err = s.recoveryActivationKV(ctx, vm.key(), revision)
		if err != nil {
			return recoveryActivationState{}, err
		}
		if state.archiveKV == nil || json.Unmarshal(state.archiveKV.Value, &state.archived) != nil ||
			state.archived.Version != 1 || !state.archived.Claim.valid(vm) {
			return recoveryActivationState{}, ErrQuorumRecoverySnapshot
		}
	}
	kv, _, err := s.recoveryActivationKV(ctx, recoveredWriterKey(vm), revision)
	if err != nil {
		return recoveryActivationState{}, err
	}
	if kv != nil {
		var writer RecoveryActivation
		if json.Unmarshal(kv.Value, &writer) != nil || !writer.valid(vm, state.seal) ||
			writer.Previous != state.archived.Claim.Ownership.Claim {
			return recoveryActivationState{}, ErrQuorumRecoverySnapshot
		}
		state.writer = &writer
		state.writerKV = kv
	}
	return state, nil
}

func (s *OwnershipStore) recoveryActivationKV(ctx context.Context, key string, revision int64) (*mvccpb.KeyValue, int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	reply, err := s.kv.Get(ctx, key, clientv3.WithRev(revision))
	if err != nil {
		return nil, 0, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if reply.Header == nil || reply.Header.ClusterId != s.clusterID {
		return nil, 0, ErrConsensusIdentity
	}
	if len(reply.Kvs) == 0 {
		return nil, reply.Header.Revision, nil
	}
	if len(reply.Kvs) != 1 || reply.Kvs[0].Lease != 0 || reply.Kvs[0].ModRevision <= 0 || len(reply.Kvs[0].Value) > 128<<10 {
		return nil, 0, ErrQuorumRecoverySnapshot
	}
	return reply.Kvs[0], reply.Header.Revision, nil
}

func (s *OwnershipStore) authorizeRecoveredWriter(ctx context.Context, claim Claim) (RecoveryActivation, error) {
	if !claim.Valid() {
		return RecoveryActivation{}, ErrOwnershipConflict
	}
	state, err := s.recoveryActivationState(ctx, claim.VM)
	if err != nil {
		return RecoveryActivation{}, err
	}
	if state.writer == nil || state.writer.RestartHold != (RecoveryRestart{}) {
		return RecoveryActivation{}, ErrOwnershipRecoveryHeld
	}
	if state.writer.Claim != claim {
		return RecoveryActivation{}, ErrOwnershipConflict
	}
	return *state.writer, nil
}

func (s *OwnershipStore) recoverWriter(ctx context.Context, request RecoveryActivationRequest, apply bool,
	verify func(context.Context, []RecoveryWriter) error) (RecoveryActivation, error) {
	if !request.valid() || (apply && verify == nil) {
		return RecoveryActivation{}, ErrOwnershipConflict
	}
	vm := request.Previous.VM
	state, err := s.recoveryActivationState(ctx, vm)
	if err != nil {
		return RecoveryActivation{}, err
	}
	if state.seal.Finalizing != "" {
		return RecoveryActivation{}, ErrQuorumRecoveryFinalizing
	}
	writer, replay, err := s.planRecoveredWriter(state, request)
	if err != nil || replay {
		return writer, err
	}
	receiptKey := recoveryIsolationPrefix + vm.ClusterID + "/" + request.ReceiptID
	record, _, err := s.recoveryActivationKV(ctx, receiptKey, state.revision)
	if err != nil {
		return RecoveryActivation{}, err
	}
	if record == nil {
		return RecoveryActivation{}, ErrQuorumRecoveryIsolation
	}
	scope := recoveryIsolationTarget{}
	if state.writerKV != nil {
		scope = recoveryIsolationTarget{Claim: request.Previous, Revision: state.writerKV.ModRevision}
	}
	receipt, err := activationIsolationReceipt(record.Value, request.ReceiptID, request.Destination, state.seal, scope, time.Now())
	if err != nil {
		return RecoveryActivation{}, err
	}
	if !apply {
		return writer, nil
	}
	if err := verify(ctx, receipt.Inventory.RetiredWriters); err != nil {
		return RecoveryActivation{}, err
	}
	if _, err := activationIsolationReceipt(record.Value, request.ReceiptID, request.Destination, state.seal, scope, time.Now()); err != nil {
		return RecoveryActivation{}, err
	}
	value, err := json.Marshal(writer)
	if err != nil {
		return RecoveryActivation{}, err
	}
	key := recoveredWriterKey(vm)
	writerGuard := clientv3.Compare(clientv3.Version(key), "=", 0)
	if state.writerKV != nil {
		writerGuard = clientv3.Compare(clientv3.ModRevision(key), "=", state.writerKV.ModRevision)
	}
	result, err := s.recoveryTxn(ctx, []clientv3.Cmp{
		clientv3.Compare(clientv3.ModRevision(string(state.sealRecord.Key)), "=", state.sealRecord.ModRevision),
		clientv3.Compare(clientv3.ModRevision(string(state.archiveKV.Key)), "=", state.archiveKV.ModRevision),
		clientv3.Compare(clientv3.ModRevision(receiptKey), "=", record.ModRevision),
		writerGuard,
	}, []clientv3.Op{clientv3.OpPut(key, string(value))}, []clientv3.Op{clientv3.OpGet(string(state.sealRecord.Key)), clientv3.OpGet(string(state.archiveKV.Key)), clientv3.OpGet(key)})
	if err != nil {
		return RecoveryActivation{}, err
	}
	if !result.Succeeded && (!recoveryTxnValueEquals(result, 0, state.sealRecord.Value) ||
		!recoveryTxnValueEquals(result, 1, state.archiveKV.Value) || !recoveryTxnValueEquals(result, 2, value)) {
		return RecoveryActivation{}, ErrOwnershipConflict
	}
	return writer, nil
}

func (s *OwnershipStore) planRecoveredWriter(state recoveryActivationState, request RecoveryActivationRequest) (RecoveryActivation, bool, error) {
	if state.writer == nil {
		if request.Previous != state.archived.Claim.Ownership.Claim {
			return RecoveryActivation{}, false, ErrOwnershipConflict
		}
		return RecoveryActivation{Version: 1, RecoveryArchive: state.seal.ArchiveSHA256, EtcdClusterID: s.clusterID,
			Previous: request.Previous, Claim: request.Claim(), ReceiptID: request.ReceiptID,
			VMArchiveSHA256: request.VMArchiveSHA256, Disk: request.Disk}, false, nil
	}
	current := *state.writer
	if request == current.request() && current.Claim == request.Claim() && current.RestartHold == (RecoveryRestart{}) {
		return current, true, nil
	}
	if current.Claim != request.Previous {
		return RecoveryActivation{}, false, ErrOwnershipConflict
	}
	if current.Disk != request.Disk {
		return RecoveryActivation{}, false, ErrRecoveryDiskUnconfirmed
	}
	if slices.Contains(current.RetiredWriters, request.Destination.NodeID) {
		return RecoveryActivation{}, false, ErrQuorumRecoveryIsolation
	}
	current.Version = 3
	current.Claim = request.Claim()
	current.LastTakeover = RecoveryTakeover{Previous: request.Previous, Destination: request.Destination,
		ReceiptID: request.ReceiptID, VMArchiveSHA256: request.VMArchiveSHA256}
	current.RetiredWriters = append(slices.Clone(current.RetiredWriters), request.Previous.Owner.NodeID)
	slices.Sort(current.RetiredWriters)
	current.RestartHold = RecoveryRestart{}
	current.LastRestart = RecoveryRestart{}
	current.CancelledRestartID = ""
	if !current.valid(request.Previous.VM, state.seal) {
		return RecoveryActivation{}, false, ErrQuorumRecoveryIsolation
	}
	return current, false, nil
}

func activationIsolationReceipt(raw []byte, operation string, destination NodeBoot, seal QuorumRecoveryHold, scope recoveryIsolationTarget, now time.Time) (QuorumIsolationReceipt, error) {
	var receipt QuorumIsolationReceipt
	if json.Unmarshal(raw, &receipt) != nil || receipt.OperationID != operation ||
		receipt.Inspector != destination || receipt.Target != scope || receipt.VerifiedAt.IsZero() || receipt.VerifiedAt.After(now) ||
		!now.Before(receipt.ExpiresAt) || !receipt.ExpiresAt.Equal(receipt.VerifiedAt.Add(recoveryIsolationValidity)) {
		return QuorumIsolationReceipt{}, ErrQuorumRecoveryIsolation
	}
	inventory, err := normalizeRecoveryWriterInventory(receipt.Inventory, receipt.Inspector)
	if err != nil || inventory.ClusterID != seal.ClusterID || inventory.ArchiveSHA256 != seal.ArchiveSHA256 ||
		inventory.SourceEtcd != seal.SourceEtcd || inventory.TargetEtcd != seal.TargetEtcd || inventory.TakeoverVM != scope.Claim.VM.ID {
		return QuorumIsolationReceipt{}, ErrQuorumRecoveryIsolation
	}
	canonical, err := json.Marshal(inventory)
	if err != nil {
		return QuorumIsolationReceipt{}, err
	}
	stored, err := json.Marshal(receipt.Inventory)
	digest := sha256.Sum256(canonical)
	if err != nil || !bytes.Equal(stored, canonical) || hex.EncodeToString(digest[:]) != receipt.InventorySHA256 {
		return QuorumIsolationReceipt{}, ErrQuorumRecoveryIsolation
	}
	return receipt, nil
}
