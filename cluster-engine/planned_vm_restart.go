package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	clientv3 "go.etcd.io/etcd/client/v3"
)

var (
	ErrPlannedVMRestartHA     = errors.New("the witnessed VM revision does not match the active HA plan")
	ErrPlannedVMRestartAccess = errors.New("the quorum identity must be able to read HA protection for planned restart")
)

const plannedVMRestartEvidence = "planned-restart:"

// PlannedVMRestart is reviewed by the enrolled agent using its journal of
// drained and sealed guest starts. The handoff ID is the restart operation ID.
type PlannedVMRestart struct {
	Handoff      Handoff `json:"handoff"`
	Revision     string  `json:"revision"`
	NextRevision string  `json:"nextRevision,omitempty"`
}

func (plan PlannedVMRestart) Valid() bool {
	move := plan.Handoff
	return move.valid() && !move.LiveMigration && move.HAApproval == "" &&
		move.Previous.Owner.NodeID == move.Destination.NodeID && ownershipDefinitionRevision.MatchString(plan.Revision) &&
		(plan.NextRevision == "" || (plan.NextRevision != plan.Revision && ownershipDefinitionRevision.MatchString(plan.NextRevision)))
}

func (plan PlannedVMRestart) Claim() Claim {
	return plan.Handoff.nextClaim()
}

func (plan PlannedVMRestart) matches(entry Ownership) bool {
	return entry.completed(plan.Handoff) && entry.Fenced.Evidence == plannedVMRestartEvidence+plan.Revision &&
		(entry.HARestart == nil || entry.HARestart.Revision == plan.NextRevision)
}

// CommitPlannedVMRestart consumes a plan verified through the host's mTLS
// agent. Quorum pins the VM record, the replacement boot and its lease, and the
// reviewed HA policy in a single transaction.
func (authority *LiveMigrationAuthority) CommitPlannedVMRestart(ctx context.Context, plan PlannedVMRestart) (Claim, error) {
	move := plan.Handoff
	vm := move.Previous.VM
	if !plan.Valid() || vm.ClusterID != authority.scope.ClusterID {
		return Claim{}, ErrOwnershipConflict
	}
	store := authority.store
	current, ownershipRevision, err := store.read(ctx, vm)
	if err != nil {
		return Claim{}, err
	}
	if current.Pending != nil {
		return Claim{}, ErrOwnershipInHandoff
	}
	if plan.matches(current) {
		return current.Claim, nil
	}
	if current.Claim != move.Previous || (current.Fenced != nil &&
		(current.Fenced.Handoff.ID == move.ID || (current.Fenced.Handoff.HAApproval != "" && !current.HAStartConfirmed))) {
		return Claim{}, ErrOwnershipConflict
	}
	policyKey := haProtectionKey(vm)
	policy, policyRevision, err := store.readHAProtection(ctx, vm, policyKey)
	if errors.Is(err, rpctypes.ErrPermissionDenied) {
		return Claim{}, ErrPlannedVMRestartAccess
	}
	if err != nil {
		return Claim{}, err
	}
	next := Ownership{Claim: plan.Claim()}
	if policy.Plan != nil {
		effective := policy.forOwnership(current)
		if plan.NextRevision == "" || effective.Plan.Source != move.Previous || effective.Plan.DefinitionRevision != plan.Revision {
			return Claim{}, ErrPlannedVMRestartHA
		}
		next.HARestart = &haRestartBinding{
			ApprovalID: policy.OperationID, ApprovalGeneration: policy.Generation,
			Source: next.Claim, Revision: plan.NextRevision,
		}
		if next.HARestart.Revision == policy.Plan.DefinitionRevision {
			return Claim{}, ErrPlannedVMRestartHA
		}
	}
	boot, lease, err := store.registrationBoot(ctx, vm, move.Destination.NodeID)
	if err != nil {
		return Claim{}, err
	}
	if boot != move.Destination {
		return Claim{}, ErrLiveMigrationSourceBootUnconfirmed
	}
	key := hostPresenceKey(vm.ClusterID, boot.NodeID)
	heartbeat, _ := json.Marshal(boot)
	next.Fenced = &FenceProof{Handoff: move, Evidence: plannedVMRestartEvidence + plan.Revision}
	written, err := store.write(ctx, next, ownershipRevision,
		clientv3.Compare(clientv3.ModRevision(policyKey), "=", policyRevision),
		clientv3.Compare(clientv3.LeaseValue(key), "=", int64(lease)),
		clientv3.Compare(clientv3.Value(key), "=", string(heartbeat)))
	if err == nil && written {
		return next.Claim, nil
	}
	current, readErr := store.Observe(ctx, vm)
	if readErr == nil && plan.matches(current) {
		return current.Claim, nil
	}
	if err == nil && readErr == nil && current.Claim == move.Previous && current.Pending == nil {
		return Claim{}, ErrLiveMigrationSourceBootUnconfirmed
	}
	return Claim{}, errors.Join(ErrOwnershipConflict, err, readErr)
}

func (proof FenceProof) validPlannedRestart() bool {
	revision, ok := strings.CutPrefix(proof.Evidence, plannedVMRestartEvidence)
	return !ok || (PlannedVMRestart{Handoff: proof.Handoff, Revision: revision}).Valid()
}
