package compute

import (
	"net/netip"
	"testing"

	"virtualization-platform/network-engine"
)

func TestGuestPolicyRequiresNewDefinitionVersion(t *testing.T) {
	vm := Definition{Version: Version, ID: NewID(), Name: "Filter fixture", VCPUs: 1, MemoryMiB: 384, DiskGiB: 1}
	initial := vm.Revision()
	policy := network.GuestPolicy{Addresses: network.GuestAddresses{netip.MustParseAddr("192.0.2.10")}}
	vm.SetGuestPolicy(policy)
	if vm.Version != GuestPolicyVersion || vm.Validate() != nil || vm.Revision() == initial {
		t.Fatal("filter must change the revision and require a host that supports the new definition format")
	}
	dir := t.TempDir()
	if err := Save(dir, vm); err != nil {
		t.Fatal(err)
	}
	saved, err := Load(dir, vm.ID)
	if err != nil || saved != vm {
		t.Fatalf("the saved traffic policy changed on load: %+v, %v", saved, err)
	}
	saved.Version = Version
	if saved.Validate() == nil {
		t.Fatal("a filtered VM was representable as a legacy definition")
	}
	vm.SetGuestPolicy(network.GuestPolicy{})
	if vm.Version != Version || vm.Revision() != initial {
		t.Fatal("removing the filter did not restore the expected definition")
	}
}
