package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
)

var (
	ErrConsensusUnavailable = errors.New("cluster quorum could not confirm the ownership record")
	ErrConsensusIdentity    = errors.New("the etcd quorum does not match the configured cluster")
	ErrOwnershipMissing     = errors.New("the VM has no cluster ownership record")
	ErrOwnershipConflict    = errors.New("the VM owner or handoff changed")
	ErrOwnershipInHandoff   = errors.New("ownership handoff is in progress")
	ErrFencingUnconfirmed   = errors.New("the previous VM owner could not be fenced")
)

const ownershipPrefix = "/bbhyper/v1/ownership/"

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type VM struct {
	ClusterID string `json:"clusterId"`
	ID        string `json:"id"`
}

type NodeBoot struct {
	NodeID string `json:"nodeId"`
	BootID string `json:"bootId"`
}

type Claim struct {
	VM         VM       `json:"vm"`
	Owner      NodeBoot `json:"owner"`
	Generation uint64   `json:"generation"`
}

type Handoff struct {
	ID            string   `json:"id"`
	Previous      Claim    `json:"previous"`
	Destination   NodeBoot `json:"destination"`
	HAApproval    string   `json:"haApproval,omitempty"`
	HAPlacement   bool     `json:"haPlacement,omitempty"`
	HAAutomatic   bool     `json:"haAutomatic,omitempty"`
	LiveMigration bool     `json:"liveMigration,omitempty"`
}

// FenceProof belongs to one handoff, including the previous owner's Linux boot.
// Evidence identifies the successful operation in the trusted fence controller.
type FenceProof struct {
	Handoff  Handoff `json:"handoff"`
	Evidence string  `json:"evidence"`
}

type Ownership struct {
	Claim            Claim                         `json:"claim"`
	Pending          *Handoff                      `json:"pending,omitempty"`
	Fenced           *FenceProof                   `json:"fenced,omitempty"`
	HAStartConfirmed bool                          `json:"haStartConfirmed,omitempty"`
	Registration     *InitialOwnershipRegistration `json:"registration,omitempty"`
	HARestart        *haRestartBinding             `json:"haRestart,omitempty"`
}

type Fencer interface {
	// Fence must be idempotent by handoff ID. It confirms durable isolation
	// of the previous writer from the VM's disks before returning a proof.
	Fence(context.Context, Handoff) (FenceProof, error)
}

type OwnershipStore struct {
	kv        clientv3.KV
	clusterID uint64
}

func newOwnershipStore(client clientv3.KV, clusterID uint64) *OwnershipStore {
	return &OwnershipStore{kv: client, clusterID: clusterID}
}

// Bootstrap records the first owner of a newly created clustered VM. Once the
// record exists, subsequent writers must go through a fenced handoff.
func (s *OwnershipStore) Bootstrap(ctx context.Context, vm VM, owner NodeBoot) (Claim, error) {
	if !vm.valid() || !owner.valid() {
		return Claim{}, ErrOwnershipConflict
	}
	claim := Claim{VM: vm, Owner: owner, Generation: 1}
	created, err := s.write(ctx, Ownership{Claim: claim}, 0)
	if err != nil {
		return Claim{}, err
	}
	if created {
		return claim, nil
	}
	current, err := s.Observe(ctx, vm)
	if err != nil {
		return Claim{}, err
	}
	if current.Claim != claim || current.Pending != nil || current.Fenced != nil {
		return Claim{}, ErrOwnershipConflict
	}
	return claim, nil
}

// Observe performs a linearizable quorum read. Stale replicas and cached local
// configuration cannot authorize a writer.
func (s *OwnershipStore) Observe(ctx context.Context, vm VM) (Ownership, error) {
	entry, _, err := s.read(ctx, vm)
	return entry, err
}

func (s *OwnershipStore) Authorize(ctx context.Context, claim Claim) error {
	if !claim.Valid() {
		return ErrOwnershipConflict
	}
	current, err := s.Observe(ctx, claim.VM)
	if err != nil {
		return err
	}
	if current.Claim != claim {
		return ErrOwnershipConflict
	}
	if current.Pending != nil {
		return ErrOwnershipInHandoff
	}
	return nil
}

// Transfer reserves ownership before fencing the source. It records no new
// owner until the previous writer is proven isolated. An interrupted or
// unsuccessful attempt is recovered using the same handoff ID.
func (s *OwnershipStore) Transfer(ctx context.Context, handoff Handoff, fencer Fencer) (Claim, error) {
	if !handoff.valid() || handoff.LiveMigration || fencer == nil {
		return Claim{}, ErrOwnershipConflict
	}
	current, revision, err := s.read(ctx, handoff.Previous.VM)
	if err != nil {
		return Claim{}, err
	}
	if current.completed(handoff) {
		return current.Claim, nil
	}
	if current.Claim != handoff.Previous || (current.Pending != nil && *current.Pending != handoff) ||
		(current.Fenced != nil && current.Fenced.Handoff.ID == handoff.ID) {
		return Claim{}, ErrOwnershipConflict
	}
	if current.Pending == nil {
		if handoff.HAApproval != "" {
			return Claim{}, ErrHAHandoffBlocked
		}
		placement, err := s.allowHostPlacement(ctx, handoff.Previous.VM.ClusterID, handoff.Destination.NodeID)
		if err != nil {
			return Claim{}, err
		}
		current.Pending = &handoff
		_, err = s.write(ctx, current, revision, placement)
		if err != nil {
			return Claim{}, err
		}
		current, revision, err = s.read(ctx, handoff.Previous.VM)
		if err != nil {
			return Claim{}, err
		}
		if current.completed(handoff) {
			return current.Claim, nil
		}
		if current.Pending == nil || *current.Pending != handoff {
			return Claim{}, ErrOwnershipConflict
		}
	}
	if handoff.HAApproval != "" {
		if err := s.authorizeHAHandoff(ctx, handoff, revision); err != nil {
			return Claim{}, err
		}
	}
	proof, err := fencer.Fence(ctx, handoff)
	if err != nil {
		return Claim{}, fmt.Errorf("%w: %w", ErrFencingUnconfirmed, err)
	}
	if proof.Handoff != handoff || !proof.valid() {
		return Claim{}, ErrFencingUnconfirmed
	}
	claim := handoff.nextClaim()
	var checks []clientv3.Cmp
	if handoff.HAApproval != "" {
		checks, err = s.haHandoffConditions(ctx, handoff)
		if err != nil {
			return Claim{}, err
		}
	}
	next := Ownership{Claim: claim, Fenced: &proof}
	if binding := current.HARestart; binding != nil && moveUsesHARestart(handoff, binding) {
		next.HARestart = binding
	}
	committed, err := s.write(ctx, next, revision, checks...)
	if err != nil {
		return Claim{}, err
	}
	if committed {
		return claim, nil
	}
	current, err = s.Observe(ctx, handoff.Previous.VM)
	if err != nil {
		return Claim{}, err
	}
	if !current.completed(handoff) {
		if handoff.HAApproval != "" {
			return Claim{}, ErrHAHandoffBlocked
		}
		return Claim{}, ErrOwnershipConflict
	}
	return current.Claim, nil
}

func (s *OwnershipStore) read(ctx context.Context, vm VM) (Ownership, int64, error) {
	if !vm.valid() {
		return Ownership{}, 0, ErrOwnershipConflict
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	result, err := s.kv.Get(ctx, vm.key())
	if err != nil {
		return Ownership{}, 0, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if result.Header == nil || result.Header.ClusterId != s.clusterID {
		return Ownership{}, 0, ErrConsensusIdentity
	}
	return decodeOwnership(vm, result.Kvs)
}

func decodeOwnership(vm VM, records []*mvccpb.KeyValue) (Ownership, int64, error) {
	if len(records) == 0 {
		return Ownership{}, 0, ErrOwnershipMissing
	}
	var entry Ownership
	kv := records[0]
	if len(records) != 1 || kv == nil || string(kv.Key) != vm.key() || kv.ModRevision <= 0 || kv.Lease != 0 || len(kv.Value) > 4096 ||
		json.Unmarshal(kv.Value, &entry) != nil || !entry.valid(vm) {
		return Ownership{}, 0, ErrOwnershipConflict
	}
	return entry, kv.ModRevision, nil
}

func (s *OwnershipStore) write(ctx context.Context, entry Ownership, revision int64, conditions ...clientv3.Cmp) (bool, error) {
	return s.writeOwnership(ctx, entry, revision, nil, conditions...)
}

func (s *OwnershipStore) writeOwnership(ctx context.Context, entry Ownership, revision int64, effects []clientv3.Op, conditions ...clientv3.Cmp) (bool, error) {
	body, err := json.Marshal(entry)
	if err != nil {
		return false, err
	}
	key := entry.Claim.VM.key()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conditions = append(conditions, clientv3.Compare(clientv3.ModRevision(key), "=", revision))
	changes := append([]clientv3.Op{clientv3.OpPut(key, string(body))}, effects...)
	result, err := s.kv.Txn(ctx).If(conditions...).Then(changes...).Commit()
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if result.Header == nil || result.Header.ClusterId != s.clusterID {
		return false, ErrConsensusIdentity
	}
	return result.Succeeded, nil
}

func (vm VM) valid() bool {
	return uuidPattern.MatchString(vm.ClusterID) && uuidPattern.MatchString(vm.ID)
}
func (vm VM) key() string { return ownershipPrefix + vm.ClusterID + "/" + vm.ID }

func (node NodeBoot) valid() bool {
	return uuidPattern.MatchString(node.NodeID) && uuidPattern.MatchString(node.BootID)
}

func (claim Claim) Valid() bool {
	return claim.VM.valid() && claim.Owner.valid() && claim.Generation != 0
}

func (move Handoff) valid() bool {
	return uuidPattern.MatchString(move.ID) && move.Previous.Valid() && move.Previous.Generation < math.MaxUint64 &&
		move.Destination.valid() && move.Destination != move.Previous.Owner && (!move.HAAutomatic || move.HAPlacement) &&
		(!move.HAPlacement || move.HAApproval != "") &&
		(!move.LiveMigration || (move.HAApproval == "" && move.Destination.NodeID != move.Previous.Owner.NodeID)) &&
		(move.HAApproval == "" || (uuidPattern.MatchString(move.HAApproval) && move.Destination.NodeID != move.Previous.Owner.NodeID))
}

func (move Handoff) nextClaim() Claim {
	return Claim{VM: move.Previous.VM, Owner: move.Destination, Generation: move.Previous.Generation + 1}
}

func (proof FenceProof) valid() bool {
	return proof.Handoff.valid() && strings.TrimSpace(proof.Evidence) != "" && len(proof.Evidence) <= 256 && proof.validPlannedRestart()
}

func (entry Ownership) valid(vm VM) bool {
	if !entry.Claim.Valid() || entry.Claim.VM != vm || (entry.Fenced == nil && entry.Claim.Generation != 1) {
		return false
	}
	if entry.Fenced != nil && (!entry.Fenced.valid() || entry.Fenced.Handoff.nextClaim() != entry.Claim) {
		return false
	}
	if entry.HAStartConfirmed && (entry.Fenced == nil || entry.Fenced.Handoff.HAApproval == "") {
		return false
	}
	if entry.Registration != nil && (entry.Claim.Generation != 1 || entry.Fenced != nil || !entry.Registration.valid()) {
		return false
	}
	if entry.HARestart != nil && !entry.HARestart.valid(entry) {
		return false
	}
	return entry.Pending == nil || (entry.Pending.valid() && entry.Pending.Previous == entry.Claim &&
		(entry.Fenced == nil || entry.Pending.ID != entry.Fenced.Handoff.ID))
}

func (entry Ownership) completed(move Handoff) bool {
	return entry.Pending == nil && entry.Fenced != nil && entry.Fenced.Handoff == move && entry.Claim == move.nextClaim()
}
