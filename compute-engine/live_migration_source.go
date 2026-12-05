package compute

import "virtualization-platform/cluster-engine"

// LiveMigrationSourceFenceRequest binds the source proof to the configuration
// and systemd invocation that participated in the sealed source operation.
type LiveMigrationSourceFenceRequest struct {
	Handoff            cluster.Handoff `json:"handoff"`
	DefinitionRevision string          `json:"definitionRevision"`
	Invocation         string          `json:"invocation"`
}
