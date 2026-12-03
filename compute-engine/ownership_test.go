package compute

import (
	"encoding/json"
	"testing"

	"virtualization-platform/cluster-engine"
)

func clusteredVMFixture() Definition {
	id := NewID()
	return Definition{
		Version: ClusterVersion, ID: id, Name: "Quorum-protected VM", VCPUs: 1, MemoryMiB: 128, DiskGiB: 1,
		Ownership: cluster.Claim{
			VM:         cluster.VM{ClusterID: NewID(), ID: id},
			Owner:      cluster.NodeBoot{NodeID: NewID(), BootID: NewID()},
			Generation: 1,
		},
	}
}

func TestClusterDefinitionRequiresAnOwnershipClaimForTheSameVM(t *testing.T) {
	d := clusteredVMFixture()
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	foreign := d
	foreign.Ownership.VM.ID = NewID()
	if err := foreign.Validate(); err == nil {
		t.Fatal("an ownership claim for a different VM was accepted")
	}
	missing := d
	missing.Ownership = cluster.Claim{}
	if err := missing.Validate(); err == nil {
		t.Fatal("a cluster definition without an ownership claim was accepted")
	}
	legacy := d
	legacy.Version = Version
	if err := legacy.Validate(); err == nil {
		t.Fatal("a legacy definition was allowed to carry a claim an older host would ignore")
	}
	legacy.Ownership = cluster.Claim{}
	if err := legacy.Validate(); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if _, exists := fields["ownership"]; exists {
		t.Fatal("the optional field changed a standalone VM's serialized definition")
	}
}
