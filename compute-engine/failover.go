package compute

import (
	"errors"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/network-engine"
)

var (
	ErrFailoverDefinition = errors.New("the local VM definition does not match the recorded source revision or ownership")
	ErrFailoverStorage    = errors.New("failover requires the original verified writable OpenZFS volume")
	ErrFailoverState      = errors.New("failover requires a VM prepared without attached installation media or host-local firmware state")
	ErrFailoverNetwork    = errors.New("the destination port group for a VM adapter could not be verified")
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

type HAFailoverRecovery struct {
	VM               cluster.VM
	ApprovalID       string
	HandoffID        string
	RequirePlacement bool
	automatic        bool
	expectedRevision string
}

func (r HAFailoverRecovery) Valid() bool {
	return ValidID(r.VM.ClusterID) && ValidID(r.VM.ID) && ValidID(r.ApprovalID) && ValidID(r.HandoffID)
}

func failoverDefinition(staged Definition, move cluster.Handoff, claim cluster.Claim, revision string) (Definition, error) {
	if !staged.Clustered() || staged.ID != move.Previous.VM.ID || claim.VM != move.Previous.VM ||
		(staged.Ownership != move.Previous && staged.Ownership != claim) {
		return Definition{}, ErrFailoverDefinition
	}
	staged.Ownership = move.Previous
	if staged.Revision() != revision {
		return Definition{}, ErrFailoverDefinition
	}
	if err := validateFailoverConfiguration(staged); err != nil {
		return Definition{}, err
	}
	staged.Ownership = claim
	return staged, nil
}

// rebaseHAStagedDefinition applies a quorum-authorized owner-only change to
// the original staging. It leaves the stored definition intact until the
// destination has fenced the source and confirmed the transfer.
func rebaseHAStagedDefinition(staged Definition, plan cluster.HAPlan) (Definition, error) {
	anchor := plan.Staging
	if anchor == nil || staged.Ownership != anchor.Source {
		return staged, nil
	}
	if !anchor.ValidFor(plan.Source) || staged.Revision() != anchor.Revision {
		return Definition{}, ErrFailoverDefinition
	}
	staged.Ownership = plan.Source
	if staged.Revision() != plan.DefinitionRevision {
		return Definition{}, ErrFailoverDefinition
	}
	return staged, nil
}

func validateFailoverConfiguration(vm Definition) error {
	if !vm.Clustered() {
		return ErrFailoverDefinition
	}
	if !vm.ZFSVolume.Valid() || (vm.StorageMove.OperationID != "" && !vm.StorageMove.SourceReleased) {
		return ErrFailoverStorage
	}
	if vm.GuestFirmware.NeedsHostSupport() || vm.AttachedISO() != (ISOAttachment{}) ||
		(vm.UbuntuAutoinstall && vm.FinishedInstallation == (ISOAttachment{})) {
		return ErrFailoverState
	}
	for _, adapter := range vm.NetworkAdapters() {
		if adapter.Connected() && adapter.Generation == "" {
			return network.ErrGroupChanged
		}
	}
	return nil
}

type HAProtectionSource struct {
	Definition
	GuestUplinkSlots uint16 `json:"guestUplinkSlots,omitempty"`
}

func (source HAProtectionSource) Plan(destinations []string) (cluster.HAPlan, error) {
	vm := source.Definition
	if err := vm.Validate(); err != nil {
		return cluster.HAPlan{}, err
	}
	if err := validateFailoverConfiguration(vm); err != nil {
		return cluster.HAPlan{}, err
	}
	if !vm.validGuestUplinkSlots(source.GuestUplinkSlots) {
		return cluster.HAPlan{}, ErrFailoverNetwork
	}
	return cluster.HAPlan{Source: vm.Ownership, DefinitionRevision: vm.Revision(), Volume: vm.ZFSVolume,
		DiskBytes: vm.SystemDiskBytes(), Destinations: destinations, GuestUplinkSlots: source.GuestUplinkSlots,
		Resources: cluster.HAResources{VCPUs: uint64(vm.VCPUs), MemoryMiB: vm.MemoryMiB}}, nil
}
