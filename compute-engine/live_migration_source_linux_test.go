//go:build linux

package compute

import (
	"errors"
	"os"
	"strings"
	"testing"

	"virtualization-platform/cluster-engine"
)

func TestNativeLiveMigrationSourceFenceProcess(t *testing.T) {
	action := os.Getenv("BBHYPER_TEST_MIGRATION_FENCE_ACTION")
	if action == "" {
		t.Skip("run the live migration KVM probe with a disposable source service")
	}
	source := cluster.NodeBoot{
		NodeID: "40034d88-f33b-4adc-9c3e-e92f09321820",
		BootID: "a49db4aa-d4a8-4598-a724-e97a3d8e8d36",
	}
	vm := os.Getenv("BBHYPER_TEST_MIGRATION_FENCE_VM")
	input := LiveMigrationSourceFenceRequest{
		Handoff: cluster.Handoff{
			ID: os.Getenv("BBHYPER_TEST_MIGRATION_FENCE_OPERATION"),
			Previous: cluster.Claim{
				VM:    cluster.VM{ClusterID: "47e98d7e-509e-452e-8584-50b762eefc09", ID: vm},
				Owner: source, Generation: 1,
			},
			Destination: cluster.NodeBoot{
				NodeID: "2045dbac-9a7e-4e8d-90a0-02167e1cd9b9",
				BootID: "a3f04842-e1d4-44ae-bf63-10174bb3bfbe",
			},
			LiveMigration: true,
		},
		DefinitionRevision: strings.Repeat("a", 64),
		Invocation:         os.Getenv("BBHYPER_TEST_MIGRATION_FENCE_INVOCATION"),
	}
	unit := os.Getenv("BBHYPER_TEST_MIGRATION_FENCE_UNIT")
	if unit != "bbh-migration-source-"+vm+".service" || !input.Valid() {
		t.Fatal("invalid source test fixture")
	}
	if action == "wrong-invocation" {
		input.Invocation = strings.Repeat("3", 32)
	}
	if action == "wrong-operation" {
		input.Handoff.ID = "83b1c6b8-8bd5-423e-90e7-db5fd6924cff"
	}
	err := retireLiveMigrationSource(t.Context(), input, os.Getenv("BBHYPER_TEST_MIGRATION_FENCE_JOURNAL"),
		os.Getenv("BBHYPER_TEST_MIGRATION_FENCE_MONITOR"), unit)
	switch action {
	case "before-completion", "wrong-invocation", "wrong-operation":
		if !errors.Is(err, ErrLiveMigrationSource) {
			t.Fatalf("unsafe source shutdown was not rejected: %v", err)
		}
	case "fence", "replay":
		if err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("unknown source fixture action %q", action)
	}
}
