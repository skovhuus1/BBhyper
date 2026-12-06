//go:build linux

package compute

import (
	"errors"
	"os"
	"strings"
	"testing"

	"virtualization-platform/cluster-engine"
)

type liveMigrationFixture struct {
	input   LiveMigrationVMRequest
	action  string
	unit    string
	journal string
	socket  string
}

func readLiveMigrationFixture(t *testing.T, role string) liveMigrationFixture {
	t.Helper()
	action := os.Getenv("BBHYPER_TEST_MIGRATION_UNIT_ACTION")
	if action == "" {
		t.Skip("run the live migration KVM probe with a disposable systemd unit")
	}
	source := cluster.NodeBoot{
		NodeID: "40034d88-f33b-4adc-9c3e-e92f09321820",
		BootID: "a49db4aa-d4a8-4598-a724-e97a3d8e8d36",
	}
	vm := os.Getenv("BBHYPER_TEST_MIGRATION_UNIT_VM")
	input := LiveMigrationVMRequest{
		Handoff: cluster.Handoff{
			ID: os.Getenv("BBHYPER_TEST_MIGRATION_UNIT_OPERATION"),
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
		Invocation:         os.Getenv("BBHYPER_TEST_MIGRATION_UNIT_INVOCATION"),
	}
	unit := os.Getenv("BBHYPER_TEST_MIGRATION_UNIT_NAME")
	expected := "bbh-migration-" + role + "-" + vm
	if (unit != expected+".service" && unit != expected+"-retry.service") || !input.Valid() {
		t.Fatal("invalid migration systemd fixture")
	}
	if action == "wrong-invocation" {
		input.Invocation = strings.Repeat("3", 32)
	}
	if action == "wrong-operation" {
		input.Handoff.ID = "83b1c6b8-8bd5-423e-90e7-db5fd6924cff"
	}
	return liveMigrationFixture{
		input: input, action: action, unit: unit,
		journal: os.Getenv("BBHYPER_TEST_MIGRATION_UNIT_JOURNAL"),
		socket:  os.Getenv("BBHYPER_TEST_MIGRATION_UNIT_MONITOR"),
	}
}

func TestNativeLiveMigrationSourceFenceProcess(t *testing.T) {
	fixture := readLiveMigrationFixture(t, "source")
	err := retireLiveMigrationSource(t.Context(), fixture.input, fixture.journal, fixture.socket, fixture.unit)
	switch fixture.action {
	case "before-completion", "wrong-invocation", "wrong-operation":
		if !errors.Is(err, ErrLiveMigrationSource) {
			t.Fatalf("unsafe source shutdown was not rejected: %v", err)
		}
	case "fence", "replay":
		if err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("unknown source fixture action %q", fixture.action)
	}
}

func TestNativeLiveMigrationDestinationActivation(t *testing.T) {
	fixture := readLiveMigrationFixture(t, "target")
	adopted := false
	adopt := func(*qmp) error {
		if fixture.action != "activate" || adopted {
			t.Fatal("the target tried to adopt its definition outside its initial activation")
		}
		adopted = true
		return nil
	}
	err := resumeLiveMigrationDestination(t.Context(), fixture.input, fixture.journal, fixture.socket, fixture.unit, adopt)
	switch fixture.action {
	case "before-completion", "wrong-invocation", "wrong-operation":
		if !errors.Is(err, ErrLiveMigrationDestination) {
			t.Fatalf("unsafe destination activation was not rejected: %v", err)
		}
	case "activate":
		if err != nil || !adopted {
			t.Fatalf("prepared destination was not adopted: %v", err)
		}
	case "replay":
		if err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("unknown destination fixture action %q", fixture.action)
	}
}
