package compute

import "virtualization-platform/cluster-engine"

// LiveMigrationVMRequest binds the named migration to one VM definition and
// systemd invocation. The host command determines its role in the handoff.
type LiveMigrationVMRequest struct {
	Handoff            cluster.Handoff `json:"handoff"`
	DefinitionRevision string          `json:"definitionRevision"`
	Invocation         string          `json:"invocation"`
}

// LiveMigrationPreparation identifies the staged destination before systemd
// has created its invocation.
type LiveMigrationPreparation struct {
	Handoff            cluster.Handoff `json:"handoff"`
	DefinitionRevision string          `json:"definitionRevision"`
}

// LiveMigrationTarget is the exact definition staged on the receiving host.
type LiveMigrationTarget struct {
	Preparation LiveMigrationPreparation `json:"preparation"`
	Definition  Definition               `json:"definition"`
}

// LiveMigrationActivation records a confirmed destination activation. The
// receipt belongs to the job and remains available after a later shutdown.
type LiveMigrationActivation struct {
	HandoffID string        `json:"handoffId"`
	Ownership cluster.Claim `json:"ownership"`
	Revision  string        `json:"revision"`
}
