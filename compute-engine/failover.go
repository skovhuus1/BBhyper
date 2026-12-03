package compute

import (
	"errors"

	"virtualization-platform/cluster-engine"
)

var (
	ErrFailoverDefinition = errors.New("the local VM definition does not match the recorded source revision or ownership")
	ErrFailoverStorage    = errors.New("failover requires the original verified writable OpenZFS volume")
	ErrFailoverState      = errors.New("failover requires a VM prepared without attached installation media or host-local firmware state")
)

type FailoverActivation struct {
	VM               cluster.VM
	HandoffID        string
	PreviousRevision string
}

func (a FailoverActivation) Valid() bool {
	return ValidID(a.VM.ClusterID) && ValidID(a.VM.ID) && ValidID(a.HandoffID) && ValidMediaDigest(a.PreviousRevision)
}

type FailoverActivationResult struct {
	HandoffID string        `json:"handoffId"`
	Ownership cluster.Claim `json:"ownership"`
	Revision  string        `json:"revision"`
	State     string        `json:"state"`
}

func failoverDefinition(staged Definition, move cluster.Handoff, claim cluster.Claim, revision string) (Definition, error) {
	if staged.Version != ClusterVersion || staged.ID != move.Previous.VM.ID || claim.VM != move.Previous.VM ||
		(staged.Ownership != move.Previous && staged.Ownership != claim) {
		return Definition{}, ErrFailoverDefinition
	}
	staged.Ownership = move.Previous
	if staged.Revision() != revision {
		return Definition{}, ErrFailoverDefinition
	}
	if !staged.ZFSVolume.Valid() || (staged.StorageMove.OperationID != "" && !staged.StorageMove.SourceReleased) {
		return Definition{}, ErrFailoverStorage
	}
	if staged.GuestFirmware.NeedsHostSupport() || staged.AttachedISO() != (ISOAttachment{}) ||
		(staged.UbuntuAutoinstall && staged.FinishedInstallation == (ISOAttachment{})) {
		return Definition{}, ErrFailoverState
	}
	staged.Ownership = claim
	return staged, nil
}
