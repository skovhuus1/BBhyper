package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
)

const recoveryVerificationPrefix = "/bbhyper/v1/recovery-verification/"

var ErrQuorumRecoveryVerification = errors.New("quorum recovery verification does not match the current recovered writer")

type RecoveryVMEvidence struct {
	Version            int          `json:"version"`
	ArchiveSHA256      string       `json:"archiveSha256"`
	TargetEtcd         uint64       `json:"targetEtcdClusterId,string"`
	Writer             Claim        `json:"writer"`
	WriterRevision     int64        `json:"writerRevision"`
	Disk               RecoveryDisk `json:"disk"`
	DefinitionRevision string       `json:"definitionRevision"`
	VerifiedAt         time.Time    `json:"verifiedAt"`
}

type RecoveryVMVerification struct {
	Writer             Claim
	Disk               RecoveryDisk
	DefinitionRevision string
}

type RecoveryVMReadiness struct {
	VMID           string              `json:"vmId"`
	ArchivedWriter Claim               `json:"archivedWriter"`
	Writer         Claim               `json:"writer,omitzero"`
	State          string              `json:"state"`
	Verification   *RecoveryVMEvidence `json:"verification,omitempty"`
}

type RecoveryReadiness struct {
	ClusterID     string                `json:"clusterId"`
	ArchiveSHA256 string                `json:"archiveSha256"`
	TargetEtcd    uint64                `json:"targetEtcdClusterId,string"`
	Revision      int64                 `json:"revision"`
	Finalizing    string                `json:"finalizing,omitempty"`
	Staged        int                   `json:"staged"`
	Verified      int                   `json:"verified"`
	VMs           []RecoveryVMReadiness `json:"vms"`
}

func recoveryVerificationPath(clusterID string) string {
	return recoveryVerificationPrefix + clusterID + "/"
}

func (proof RecoveryVMEvidence) valid(vm VM) bool {
	return proof.Version == 1 && proof.Writer.Valid() && proof.Writer.VM == vm && proof.WriterRevision > 0 &&
		proof.TargetEtcd != 0 && validRecoveryDigest(proof.ArchiveSHA256) && proof.Disk.valid() &&
		validRecoveryDigest(proof.DefinitionRevision) && !proof.VerifiedAt.IsZero()
}

func (proof RecoveryVMEvidence) matches(seal QuorumRecoveryHold, writer RecoveryActivation, revision int64) bool {
	return proof.ArchiveSHA256 == seal.ArchiveSHA256 && proof.TargetEtcd == seal.TargetEtcd &&
		proof.Writer == writer.Claim && proof.WriterRevision == revision && proof.Disk == writer.Disk
}

func decodeRecoveryVerification(kv *mvccpb.KeyValue, vm VM) (RecoveryVMEvidence, error) {
	var proof RecoveryVMEvidence
	if kv == nil || kv.Lease != 0 || kv.ModRevision <= 0 || len(kv.Value) > 4096 ||
		json.Unmarshal(kv.Value, &proof) != nil || !proof.valid(vm) || proof.WriterRevision >= kv.ModRevision {
		return RecoveryVMEvidence{}, ErrQuorumRecoveryVerification
	}
	return proof, nil
}

func (s *OwnershipStore) verifyRecoveryVM(ctx context.Context, request RecoveryVMVerification) (RecoveryVMEvidence, error) {
	if !request.Writer.Valid() || !request.Disk.valid() || !validRecoveryDigest(request.DefinitionRevision) {
		return RecoveryVMEvidence{}, ErrQuorumRecoveryVerification
	}
	vm := request.Writer.VM
	scope, err := s.recoveryActivationState(ctx, vm)
	if err != nil {
		return RecoveryVMEvidence{}, err
	}
	if scope.seal.Finalizing != "" {
		return RecoveryVMEvidence{}, ErrQuorumRecoveryFinalizing
	}
	if scope.writer == nil || scope.writer.Claim != request.Writer || scope.writer.RestartHold != (RecoveryRestart{}) {
		return RecoveryVMEvidence{}, ErrQuorumRecoveryVerification
	}
	if scope.writer.Disk != request.Disk {
		return RecoveryVMEvidence{}, ErrRecoveryDiskUnconfirmed
	}
	key := recoveryVerificationPath(vm.ClusterID) + vm.ID
	existing, _, err := s.recoveryActivationKV(ctx, key, scope.revision)
	if err != nil {
		return RecoveryVMEvidence{}, err
	}
	var existingRevision int64
	if existing != nil {
		proof, err := decodeRecoveryVerification(existing, vm)
		if err != nil {
			return RecoveryVMEvidence{}, err
		}
		if proof.matches(scope.seal, *scope.writer, scope.writerKV.ModRevision) &&
			proof.DefinitionRevision == request.DefinitionRevision {
			return proof, nil
		}
		existingRevision = existing.ModRevision
	}
	proof := RecoveryVMEvidence{
		Version: 1, ArchiveSHA256: scope.seal.ArchiveSHA256, TargetEtcd: s.clusterID,
		Writer: request.Writer, WriterRevision: scope.writerKV.ModRevision, Disk: request.Disk,
		DefinitionRevision: request.DefinitionRevision, VerifiedAt: time.Now().UTC(),
	}
	body, err := json.Marshal(proof)
	if err != nil {
		return RecoveryVMEvidence{}, err
	}
	sealKey, archiveKey, writerKey := string(scope.sealRecord.Key), string(scope.archiveKV.Key), string(scope.writerKV.Key)
	checks := []clientv3.Cmp{
		clientv3.Compare(clientv3.ModRevision(sealKey), "=", scope.sealRecord.ModRevision),
		clientv3.Compare(clientv3.ModRevision(archiveKey), "=", scope.archiveKV.ModRevision),
		clientv3.Compare(clientv3.ModRevision(writerKey), "=", scope.writerKV.ModRevision),
		clientv3.Compare(clientv3.ModRevision(key), "=", existingRevision),
	}
	result, err := s.recoveryTxn(ctx, checks, []clientv3.Op{clientv3.OpPut(key, string(body))},
		[]clientv3.Op{clientv3.OpGet(sealKey), clientv3.OpGet(archiveKey), clientv3.OpGet(writerKey), clientv3.OpGet(key)})
	if err != nil {
		return RecoveryVMEvidence{}, err
	}
	if result.Succeeded {
		return proof, nil
	}
	// A concurrent identical verification can return the committed receipt.
	if len(result.Responses) != 4 || !recoveryTxnRevisionEquals(result, 0, scope.sealRecord.ModRevision) ||
		!recoveryTxnRevisionEquals(result, 1, scope.archiveKV.ModRevision) ||
		!recoveryTxnRevisionEquals(result, 2, scope.writerKV.ModRevision) {
		return RecoveryVMEvidence{}, ErrQuorumRecoveryVerification
	}
	prior := result.Responses[3].GetResponseRange()
	if prior == nil || len(prior.Kvs) != 1 {
		return RecoveryVMEvidence{}, ErrQuorumRecoveryVerification
	}
	saved, err := decodeRecoveryVerification(prior.Kvs[0], vm)
	if err != nil || !saved.matches(scope.seal, *scope.writer, scope.writerKV.ModRevision) ||
		saved.DefinitionRevision != request.DefinitionRevision {
		return RecoveryVMEvidence{}, ErrQuorumRecoveryVerification
	}
	return saved, nil
}

func (s *OwnershipStore) recoveryReadiness(ctx context.Context, clusterID string) (RecoveryReadiness, error) {
	scope, err := s.recoveryCatalog(ctx, clusterID)
	if err != nil {
		return RecoveryReadiness{}, err
	}
	verified, err := s.recoveryVerifications(ctx, scope)
	if err != nil {
		return RecoveryReadiness{}, err
	}
	report := RecoveryReadiness{ClusterID: clusterID, ArchiveSHA256: scope.seal.ArchiveSHA256,
		TargetEtcd: s.clusterID, Revision: scope.revision, Finalizing: scope.seal.Finalizing, Staged: len(scope.staged),
		VMs: make([]RecoveryVMReadiness, 0, len(scope.archived))}
	for _, archived := range scope.archived {
		row := RecoveryVMReadiness{VMID: archived.Ownership.Claim.VM.ID, ArchivedWriter: archived.Ownership.Claim, State: "awaiting-recovery"}
		if current, ok := scope.activated[row.VMID]; ok {
			row.Writer = current.activation.Claim
			row.State = "awaiting-verification"
			if current.activation.RestartHold != (RecoveryRestart{}) {
				row.State = "restart-held"
			} else if entry, ok := verified[row.VMID]; ok && entry.proof.matches(scope.seal, current.activation, current.revision) {
				row.State = "verified"
				row.Verification = &entry.proof
				report.Verified++
			}
		}
		report.VMs = append(report.VMs, row)
	}
	return report, nil
}

type recoveryVerificationEntry struct {
	proof    RecoveryVMEvidence
	revision int64
}

func (s *OwnershipStore) recoveryVerifications(ctx context.Context, scope recoveryCatalog) (map[string]recoveryVerificationEntry, error) {
	clusterID := scope.seal.ClusterID
	prefix := recoveryVerificationPath(clusterID)
	verified := make(map[string]recoveryVerificationEntry)
	_, err := s.recoveryRange(ctx, prefix, scope.revision, func(kv *mvccpb.KeyValue) error {
		vm := VM{ClusterID: clusterID, ID: strings.TrimPrefix(string(kv.Key), prefix)}
		proof, err := decodeRecoveryVerification(kv, vm)
		if err != nil {
			return err
		}
		verified[vm.ID] = recoveryVerificationEntry{proof: proof, revision: kv.ModRevision}
		return nil
	})
	return verified, err
}
