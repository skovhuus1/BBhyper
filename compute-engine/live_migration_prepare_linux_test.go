//go:build linux

package compute

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"virtualization-platform/cluster-engine"
)

func TestNativeIncomingLaunchPermit(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root to verify the launcher permit ownership")
	}
	randomID, err := os.ReadFile("/proc/sys/kernel/random/uuid")
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimSpace(string(randomID))
	if !ValidID(id) {
		t.Fatal("the test requires a valid fresh VM ID")
	}
	directory := filepath.Dir(SocketPath(id))
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Remove(filepath.Join(directory, incomingVMPermit))
		_ = os.Remove(filepath.Join(directory, ownershipPermit))
		_ = os.Remove(directory)
	})
	claim := cluster.Claim{
		VM: cluster.VM{ClusterID: "47e98d7e-509e-452e-8584-50b762eefc09", ID: id},
		Owner: cluster.NodeBoot{
			NodeID: "40034d88-f33b-4adc-9c3e-e92f09321820",
			BootID: "a49db4aa-d4a8-4598-a724-e97a3d8e8d36",
		},
		Generation: 1,
	}
	d := Definition{Version: ClusterVersion, ID: id, Ownership: claim}
	invocation := strings.Repeat("a", 32)
	t.Setenv("INVOCATION_ID", invocation)
	request := LiveMigrationVMRequest{
		Handoff: cluster.Handoff{
			ID: "83b1c6b8-8bd5-423e-90e7-db5fd6924cff", Previous: claim, LiveMigration: true,
			Destination: cluster.NodeBoot{
				NodeID: "2045dbac-9a7e-4e8d-90a0-02167e1cd9b9",
				BootID: "a3f04842-e1d4-44ae-bf63-10174bb3bfbe",
			},
		},
		DefinitionRevision: d.Revision(), Invocation: invocation,
		CPU: LiveMigrationCPU{Machine: "pc-q35-10.0", Fingerprint: strings.Repeat("d", 64), TSCFrequency: 2_500_000_000},
	}
	data, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeVMRuntimePermit(directory, incomingVMPermit, data); err != nil {
		t.Fatal(err)
	}
	if incoming, err := incomingMigrationLaunch(d, directory); err != nil || incoming == nil || *incoming != request {
		t.Fatalf("the incoming invocation was not authorized: %v, %v", incoming, err)
	}
	t.Setenv("INVOCATION_ID", strings.Repeat("b", 32))
	if incoming, err := incomingMigrationLaunch(d, directory); err == nil || incoming != nil {
		t.Fatalf("a new invocation reused the previous permit: %v, %v", incoming, err)
	}
	t.Setenv("INVOCATION_ID", invocation)
	changed := d
	changed.Name = "changed"
	if incoming, err := incomingMigrationLaunch(changed, directory); err == nil || incoming != nil {
		t.Fatalf("a changed VM definition reused the permit: %v, %v", incoming, err)
	}
	if err := os.Chown(filepath.Join(directory, incomingVMPermit), 65534, 65534); err != nil {
		t.Fatal(err)
	}
	if incoming, err := incomingMigrationLaunch(d, directory); err == nil || incoming != nil {
		t.Fatalf("an unprivileged permit was accepted: %v, %v", incoming, err)
	}
	if err := os.Remove(filepath.Join(directory, incomingVMPermit)); err != nil {
		t.Fatal(err)
	}
	if incoming, err := incomingMigrationLaunch(d, directory); err == nil || incoming != nil {
		t.Fatalf("the incoming invocation fell through to an ordinary boot: %v, %v", incoming, err)
	}
	owned, err := vmOwnershipPermit(d, directory)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeVMRuntimePermit(directory, ownershipPermit, owned[:]); err != nil {
		t.Fatal(err)
	}
	if incoming, err := incomingMigrationLaunch(d, directory); err != nil || incoming != nil {
		t.Fatalf("ordinary authorized boot changed: %v, %v", incoming, err)
	}
}

func TestNativeQMPIncomingLaunch(t *testing.T) {
	raw := os.Getenv("BBHYPER_TEST_MIGRATION_QEMU_ARGUMENTS")
	if raw == "" {
		t.Skip("run the live migration KVM probe for the receiving process")
	}
	var arguments []string
	if err := json.Unmarshal([]byte(raw), &arguments); err != nil || len(arguments) == 0 {
		t.Fatalf("invalid receiving QEMU arguments: %v", err)
	}
	if err := runIncomingQEMU(t.Context(), arguments); err != nil {
		t.Fatal(err)
	}
}
