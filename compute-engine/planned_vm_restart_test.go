package compute

import (
	"errors"
	"reflect"
	"testing"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/storage-engine"
)

func TestAdoptRestartDefinitionPreservesReviewedVM(t *testing.T) {
	node := NewID()
	id := NewID()
	old := cluster.Claim{VM: cluster.VM{ClusterID: NewID(), ID: id},
		Owner: cluster.NodeBoot{NodeID: node, BootID: NewID()}, Generation: 2}
	vm := Definition{Version: ClusterVersion, ID: id, Name: "Maintenance VM", VCPUs: 1, MemoryMiB: 256, DiskGiB: 1,
		ISO: "fixture.iso", ZFSVolume: storage.VMVolumeRef{PoolGUID: "1", VolumeGUID: "2"}, Ownership: old}
	if err := vm.Validate(); err != nil {
		t.Fatal(err)
	}
	plan := cluster.PlannedVMRestart{Revision: vm.Revision(), Handoff: cluster.Handoff{ID: NewID(),
		Previous: old, Destination: cluster.NodeBoot{NodeID: node, BootID: NewID()}}}
	adopted, err := adoptRestartDefinition(vm, plan)
	if err != nil || adopted.Ownership != plan.Claim() {
		t.Fatalf("the VM could not adopt its successor boot: %+v, %v", adopted.Ownership, err)
	}
	expected := vm
	expected.Ownership = plan.Claim()
	plan.NextRevision = expected.Revision()
	if !reflect.DeepEqual(adopted, expected) {
		t.Fatal("restart changed more than the owner of the verified definition")
	}
	if replay, err := adoptRestartDefinition(adopted, plan); err != nil || !reflect.DeepEqual(replay, adopted) {
		t.Fatalf("restart adoption could not be replayed: %v", err)
	}
	altered := plan
	altered.NextRevision = clusteredVMFixture().Revision()
	if _, err := adoptRestartDefinition(vm, altered); !errors.Is(err, ErrFailoverDefinition) {
		t.Fatalf("an unreviewed new revision was accepted: %v", err)
	}
	adopted.ZFSVolume.VolumeGUID = "3"
	if _, err := adoptRestartDefinition(adopted, plan); !errors.Is(err, ErrFailoverDefinition) {
		t.Fatalf("a changed system disk was accepted: %v", err)
	}
}
