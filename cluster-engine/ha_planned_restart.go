package cluster

import (
	"context"
	"errors"
	"strings"
)

// The witnessed owner change carries the original approval across the
// restart without granting management write access to HA policies or consent.
type haRestartBinding struct {
	ApprovalID         string `json:"approvalId"`
	ApprovalGeneration uint64 `json:"approvalGeneration"`
	Source             Claim  `json:"source"`
	Revision           string `json:"revision"`
}

func (binding haRestartBinding) valid(entry Ownership) bool {
	if !uuidPattern.MatchString(binding.ApprovalID) || binding.ApprovalGeneration == 0 ||
		!haDefinitionRevision.MatchString(binding.Revision) || !binding.Source.Valid() || entry.Fenced == nil {
		return false
	}
	if moveUsesHARestart(entry.Fenced.Handoff, &binding) {
		return true
	}
	return entry.Claim == binding.Source && strings.HasPrefix(entry.Fenced.Evidence, plannedVMRestartEvidence)
}

func moveUsesHARestart(move Handoff, binding *haRestartBinding) bool {
	return move.HAApproval == binding.ApprovalID && move.Previous == binding.Source
}

func (policy HAProtection) forOwnership(entry Ownership) HAProtection {
	binding := entry.HARestart
	if binding == nil || policy.Plan == nil || policy.OperationID != binding.ApprovalID ||
		policy.Generation != binding.ApprovalGeneration {
		return policy
	}
	plan := *policy.Plan
	anchor := HAStagingAnchor{Source: plan.Source, Revision: plan.DefinitionRevision}
	if !anchor.ValidFor(binding.Source) || anchor.Revision == binding.Revision {
		return policy
	}
	plan.Source, plan.DefinitionRevision = binding.Source, binding.Revision
	plan.Staging = &anchor
	policy.Plan = &plan
	return policy
}

func (s *OwnershipStore) readEffectiveHAProtection(ctx context.Context, vm VM) (HAProtection, int64, error) {
	policy, revision, err := s.readHAProtection(ctx, vm, haProtectionKey(vm))
	if err != nil || policy.Plan == nil {
		return policy, revision, err
	}
	ownership, _, err := s.read(ctx, vm)
	if errors.Is(err, ErrOwnershipMissing) {
		return policy, revision, nil
	}
	if err != nil {
		return HAProtection{}, 0, err
	}
	return policy.forOwnership(ownership), revision, nil
}
