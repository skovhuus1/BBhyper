package compute

import (
	"errors"

	"virtualization-platform/cluster-engine"
)

var ErrPlannedVMRestartWitness = errors.New("no drained restart connects the VM's previous ownership to this boot")

// PlannedRestartWitness returns the operation that connects the former writer
// and the current node boot through the locally verified restart journal.
type PlannedRestartWitness func(previous, current cluster.NodeBoot) (string, error)

func adoptRestartDefinition(current Definition, plan cluster.PlannedVMRestart) (Definition, error) {
	move := plan.Handoff
	claim := plan.Claim()
	if !plan.Valid() || current.ID != move.Previous.VM.ID ||
		(current.Ownership != move.Previous && current.Ownership != claim) {
		return Definition{}, ErrFailoverDefinition
	}
	current.Ownership = move.Previous
	if current.Revision() != plan.Revision {
		return Definition{}, ErrFailoverDefinition
	}
	current.Ownership = claim
	if plan.NextRevision != "" && current.Revision() != plan.NextRevision {
		return Definition{}, ErrFailoverDefinition
	}
	return current, current.Validate()
}
