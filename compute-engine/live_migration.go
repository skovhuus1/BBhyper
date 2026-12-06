package compute

import (
	"errors"
	"regexp"

	"virtualization-platform/cluster-engine"
)

var systemdInvocationID = regexp.MustCompile(`^[0-9a-f]{32}$`)

var (
	ErrLiveMigrationTransferFailed  = errors.New("QEMU reported a terminal failure for the live migration transfer")
	ErrLiveMigrationDestinationBusy = errors.New("the VM is in use on the destination host")
)

// LiveMigrationVMRequest binds the named migration to one VM definition and
// systemd invocation. The host command determines its role in the handoff.
type LiveMigrationVMRequest struct {
	Handoff            cluster.Handoff `json:"handoff"`
	DefinitionRevision string          `json:"definitionRevision"`
	Invocation         string          `json:"invocation"`
}

func (input LiveMigrationVMRequest) Valid() bool {
	return (LiveMigrationPreparation{Handoff: input.Handoff, DefinitionRevision: input.DefinitionRevision}).Valid() &&
		systemdInvocationID.MatchString(input.Invocation) && input.Invocation != "00000000000000000000000000000000"
}

// LiveMigrationPreparation identifies the VM and revision before its systemd
// invocation has been confirmed on either host.
type LiveMigrationPreparation struct {
	Handoff            cluster.Handoff `json:"handoff"`
	DefinitionRevision string          `json:"definitionRevision"`
}

func (input LiveMigrationPreparation) Valid() bool {
	return input.Handoff.ValidForLiveMigration() && ValidMediaDigest(input.DefinitionRevision)
}

func (input LiveMigrationPreparation) matchesDefinition(d Definition) bool {
	return input.Valid() && d.Clustered() && d.Ownership == input.Handoff.Previous && d.Revision() == input.DefinitionRevision
}

// LiveMigrationSource describes the running source observed by the owning host.
type LiveMigrationSource struct {
	Request    LiveMigrationVMRequest `json:"request"`
	Definition Definition             `json:"definition"`
}

func (source LiveMigrationSource) ValidFor(input LiveMigrationPreparation) bool {
	return source.Request.Valid() && source.Request.Handoff == input.Handoff &&
		source.Request.DefinitionRevision == input.DefinitionRevision &&
		source.Definition.Validate() == nil && input.matchesDefinition(source.Definition)
}

// LiveMigrationTarget is the exact definition staged on the receiving host.
type LiveMigrationTarget struct {
	Preparation LiveMigrationPreparation `json:"preparation"`
	Definition  Definition               `json:"definition"`
}

func (target LiveMigrationTarget) Valid() bool {
	return target.Definition.Validate() == nil && target.Preparation.matchesDefinition(target.Definition)
}

// LiveMigrationActivation records a confirmed destination activation. The
// receipt belongs to the job and remains available after a later shutdown.
type LiveMigrationActivation struct {
	HandoffID  string        `json:"handoffId"`
	Invocation string        `json:"invocation"`
	Ownership  cluster.Claim `json:"ownership"`
	Revision   string        `json:"revision"`
}

func (result LiveMigrationActivation) ValidFor(input LiveMigrationVMRequest) bool {
	move := input.Handoff
	return input.Valid() && result.HandoffID == move.ID && result.Invocation == input.Invocation &&
		result.Ownership.VM == move.Previous.VM && result.Ownership.Owner == move.Destination &&
		result.Ownership.Generation == move.Previous.Generation+1 && ValidMediaDigest(result.Revision)
}
