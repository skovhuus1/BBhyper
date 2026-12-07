package compute

import (
	"errors"
	"testing"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/storage-engine"
)

func TestFailoverAdoptsOnlyTheOriginalDefinition(t *testing.T) {
	staged := clusteredVMFixture()
	staged.ZFSVolume = storage.VMVolumeRef{PoolGUID: "100", VolumeGUID: "200"}
	move := cluster.Handoff{ID: NewID(), Previous: staged.Ownership,
		Destination: cluster.NodeBoot{NodeID: NewID(), BootID: NewID()}}
	claim := move.Previous
	claim.Owner, claim.Generation = move.Destination, claim.Generation+1
	revision := staged.Revision()
	adopted, err := failoverDefinition(staged, move, claim, revision)
	if err != nil || adopted.Ownership != claim || adopted.ZFSVolume != staged.ZFSVolume {
		t.Fatalf("adopted definition = %+v, %v", adopted, err)
	}
	replayed, err := failoverDefinition(adopted, move, claim, revision)
	if err != nil || replayed.Revision() != adopted.Revision() {
		t.Fatalf("retry changed the adopted definition: %+v, %v", replayed, err)
	}
	changed := adopted
	changed.ZFSVolume.VolumeGUID = "201"
	if _, err := failoverDefinition(changed, move, claim, revision); !errors.Is(err, ErrFailoverDefinition) {
		t.Fatalf("replacement disk was accepted for the source revision: %v", err)
	}
	changed = staged
	changed.Ownership.Owner.BootID = NewID()
	if _, err := failoverDefinition(changed, move, claim, revision); !errors.Is(err, ErrFailoverDefinition) {
		t.Fatalf("unrelated boot was accepted: %v", err)
	}
	changed = staged
	changed.ZFSVolume = storage.VMVolumeRef{}
	if _, err := failoverDefinition(changed, move, claim, changed.Revision()); !errors.Is(err, ErrFailoverStorage) {
		t.Fatalf("a definition without a proven disk was accepted: %v", err)
	}
	changed = staged
	changed.GuestFirmware.Mode = FirmwareUEFI
	if _, err := failoverDefinition(changed, move, claim, changed.Revision()); !errors.Is(err, ErrFailoverState) {
		t.Fatalf("unstaged firmware state was accepted: %v", err)
	}
}

func TestFailoverReusesStagingAfterPlannedBoots(t *testing.T) {
	staged := clusteredVMFixture()
	staged.ZFSVolume = storage.VMVolumeRef{PoolGUID: "100", VolumeGUID: "200"}
	current := staged
	current.Ownership.Owner.BootID = NewID()
	current.Ownership.Generation += 2
	plan := cluster.HAPlan{Source: current.Ownership, DefinitionRevision: current.Revision(),
		Staging: &cluster.HAStagingAnchor{Source: staged.Ownership, Revision: staged.Revision()}}
	move := cluster.Handoff{ID: NewID(), Previous: current.Ownership,
		Destination: cluster.NodeBoot{NodeID: NewID(), BootID: NewID()}}
	claim := move.Previous
	claim.Owner, claim.Generation = move.Destination, claim.Generation+1

	reviewed, err := rebaseHAStagedDefinition(staged, plan)
	if err != nil || reviewed.Ownership != current.Ownership || reviewed.Revision() != plan.DefinitionRevision {
		t.Fatalf("the approved definition did not follow the source reboot: %v", err)
	}
	adopted, err := failoverDefinition(reviewed, move, claim, plan.DefinitionRevision)
	if err != nil || adopted.Ownership != claim || adopted.ZFSVolume != staged.ZFSVolume {
		t.Fatalf("recovery did not adopt the approved system disk: %v", err)
	}
	replayed, err := rebaseHAStagedDefinition(adopted, plan)
	if err != nil || replayed.Revision() != adopted.Revision() {
		t.Fatalf("a retry rebased an already adopted VM: %v", err)
	}
	changed := staged
	changed.VCPUs++
	if _, err := rebaseHAStagedDefinition(changed, plan); !errors.Is(err, ErrFailoverDefinition) {
		t.Fatalf("the staged definition could change its hardware: %v", err)
	}
	plan.DefinitionRevision = staged.Revision()
	if _, err := rebaseHAStagedDefinition(staged, plan); !errors.Is(err, ErrFailoverDefinition) {
		t.Fatalf("the replacement revision was ignored: %v", err)
	}
}
