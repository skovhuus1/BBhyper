//go:build linux

package compute

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"virtualization-platform/cluster-engine"
)

type liveMigrationFixture struct {
	input   LiveMigrationVMRequest
	action  string
	unit    string
	journal string
	socket  string
}

func TestNativeLiveMigrationDestinationDiscard(t *testing.T) {
	fixture := readLiveMigrationFixture(t, "target")
	if fixture.action != "discard" {
		t.Fatal("invalid discard fixture")
	}
	claim := fixture.input.Handoff.Previous
	d := Definition{Version: ClusterVersion, ID: claim.VM.ID, Name: "Disposable receiver",
		VCPUs: 2, MemoryMiB: 192, DiskGiB: 1, Ownership: claim}
	input := LiveMigrationPreparation{Handoff: fixture.input.Handoff, DefinitionRevision: d.Revision()}
	name := incomingMigrationIntentName(d.ID)
	runtime := filepath.Dir(SocketPath(d.ID))
	if err := os.Mkdir(runtime, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Remove(filepath.Join(runtime, incomingVMPermit))
		_ = os.Remove(runtime)
	})
	writePermit := func(permit LiveMigrationVMRequest) {
		t.Helper()
		data, err := json.Marshal(permit)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeVMRuntimePermit(runtime, incomingVMPermit, data); err != nil {
			t.Fatal(err)
		}
	}
	directory := t.TempDir()
	record := liveMigrationPreparationRecord{LiveMigrationPreparation: input, CreatedDefinition: true}
	if err := writePrivateJobRecord(directory, name, record); err != nil {
		t.Fatal(err)
	}
	if err := Save(directory, d); err != nil {
		t.Fatal(err)
	}
	permit := fixture.input
	permit.DefinitionRevision = d.Revision()
	wrong := permit
	wrong.Invocation = strings.Repeat("3", 32)
	writePermit(wrong)
	if err := discardIncomingMigration(t.Context(), directory, fixture.unit, input); err == nil {
		t.Fatal("the receiver was discarded with another invocation's permit")
	}
	wrong = permit
	wrong.Handoff.ID = NewID()
	writePermit(wrong)
	if err := discardIncomingMigration(t.Context(), directory, fixture.unit, input); err == nil {
		t.Fatal("the receiver was discarded with another operation's permit")
	}
	if _, err := Load(directory, d.ID); err != nil {
		t.Fatalf("a refused discard removed the definition: %v", err)
	}
	unit, err := readLiveMigrationUnit(t.Context(), fixture.unit)
	if err != nil || unit.state != "active" || unit.invocation != permit.Invocation {
		t.Fatalf("a refused discard stopped the receiving invocation: %v, %v", unit, err)
	}
	writePermit(permit)
	if err := discardIncomingMigration(t.Context(), directory, fixture.unit, input); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(directory, d.ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("discard retained the temporary definition: %v", err)
	}
	if err := discardIncomingMigration(t.Context(), directory, fixture.unit, input); err != nil {
		t.Fatalf("discard did not replay safely: %v", err)
	}

	// If stopping QEMU and deleting the definition were durable before the
	// worker lost its response, the remaining journal can still be removed.
	record.StopInvocation, record.StopGroup = unit.invocation, unit.group
	if err := writePrivateJobRecord(directory, name, record); err != nil {
		t.Fatal(err)
	}
	if err := discardIncomingMigration(t.Context(), directory, fixture.unit, input); err != nil {
		t.Fatalf("could not finish the interrupted discard: %v", err)
	}

	if err := Save(directory, d); err != nil {
		t.Fatal(err)
	}
	record = liveMigrationPreparationRecord{LiveMigrationPreparation: input}
	if err := writePrivateJobRecord(directory, name, record); err != nil {
		t.Fatal(err)
	}
	if err := discardIncomingMigration(t.Context(), directory, fixture.unit, input); err != nil {
		t.Fatal(err)
	}
	if saved, err := Load(directory, d.ID); err != nil || saved.Revision() != d.Revision() {
		t.Fatalf("discard changed a pre-existing definition: %v", err)
	}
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

func TestNativeLiveMigrationPrepareSource(t *testing.T) {
	fixture := readLiveMigrationFixture(t, "source")
	claim := fixture.input.Handoff.Previous
	d := Definition{Version: ClusterVersion, ID: claim.VM.ID, Name: "Disposable source",
		VCPUs: 2, MemoryMiB: 192, DiskGiB: 1, Ownership: claim}
	want := fixture.input
	want.DefinitionRevision = d.Revision()
	input := LiveMigrationPreparation{Handoff: want.Handoff, DefinitionRevision: want.DefinitionRevision}
	capture := func(input LiveMigrationPreparation, dir string) (LiveMigrationVMRequest, error) {
		request, _, err := captureLiveMigrationSource(t.Context(), input, dir, fixture.socket, fixture.unit, d.VCPUs)
		return request, err
	}
	if fixture.action == "replay-at-cutover" {
		if _, err := capture(input, t.TempDir()); !errors.Is(err, cluster.ErrLiveMigrationNotReady) {
			t.Fatalf("adopted a previously unrecorded source during a transfer: %v", err)
		}
		if got, err := capture(input, fixture.journal); err != nil || got != want {
			t.Fatalf("lost the prepared invocation during the transfer: %+v, %v", got, err)
		}
		return
	}
	if fixture.action != "prepare" {
		t.Fatalf("unknown source preparation action %q", fixture.action)
	}
	unit, inspected, err := readLiveMigrationSourceRuntime(t.Context(), input, fixture.unit, nil)
	if err != nil || inspected != want {
		t.Fatalf("source inspection saw another invocation: %+v, %v", inspected, err)
	}
	_, profile, err := inspectLiveMigrationSourceQMP(t.Context(), fixture.socket, unit, 0, d.VCPUs)
	if err != nil || !profile.Valid() {
		t.Fatalf("source inspection could not confirm the running guest CPU: %+v, %v", profile, err)
	}
	if err := verifyLiveMigrationCPU(t.Context(), d, profile); err != nil {
		t.Fatalf("destination probe failed to reproduce the actual source CPU %+v: %v", profile, err)
	}
	changedCPU := profile
	changedCPU.Fingerprint = strings.Repeat("0", 64)
	if err := verifyLiveMigrationCPU(t.Context(), d, changedCPU); !errors.Is(err, ErrLiveMigrationCPUMismatch) {
		t.Fatalf("a different guest CPU identity was accepted: %v", err)
	}
	changedCPU = profile
	changedCPU.Machine = "pc-q35-999.0"
	if err := verifyLiveMigrationCPU(t.Context(), d, changedCPU); !errors.Is(err, ErrLiveMigrationCPUMismatch) {
		t.Fatalf("an unavailable machine type was accepted: %v", err)
	}
	var inspectionRecord liveMigrationSourceRecord
	if err := readPrivateJobRecord(fixture.journal, liveMigrationSourcePreparationName(want.Handoff), &inspectionRecord); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source inspection created a preparation record: %v", err)
	}
	if got, err := capture(input, fixture.journal); err != nil || got != want {
		t.Fatalf("captured another source invocation: %+v, %v", got, err)
	}
	wrongRevision := input
	wrongRevision.DefinitionRevision = strings.Repeat("b", 64)
	if _, err := capture(wrongRevision, fixture.journal); !errors.Is(err, cluster.ErrOwnershipConflict) {
		t.Fatalf("adopted another definition revision: %v", err)
	}
	name := liveMigrationSourcePreparationName(want.Handoff)
	var saved liveMigrationSourceRecord
	if err := readPrivateJobRecord(fixture.journal, name, &saved); err != nil {
		t.Fatalf("the exact source was not recorded before responding: %v", err)
	}
	if saved.CPU != profile {
		t.Fatalf("the observed source CPU was not recorded: %+v", saved.CPU)
	}
	bad := saved
	bad.PID++
	otherJournal := t.TempDir()
	if err := writePrivateJobRecord(otherJournal, name, bad); err != nil {
		t.Fatal(err)
	}
	if _, err := capture(input, otherJournal); !errors.Is(err, cluster.ErrOwnershipConflict) {
		t.Fatalf("adopted another QEMU socket peer: %v", err)
	}
	if got, err := capture(input, fixture.journal); err != nil || got != want {
		t.Fatalf("replay did not return the same source invocation: %+v, %v", got, err)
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

func TestNativeLiveMigrationSourceCancellation(t *testing.T) {
	fixture := readLiveMigrationFixture(t, "source")
	err := cancelLiveMigrationSource(t.Context(), fixture.input, fixture.journal, fixture.socket, fixture.unit)
	switch fixture.action {
	case "wrong-invocation", "wrong-operation", "after-cutover":
		if !errors.Is(err, ErrLiveMigrationSourceCancellation) {
			t.Fatalf("unsafe source cancellation was not rejected: %v", err)
		}
	case "cancel", "without-transfer", "replay":
		if err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("unknown source cancellation fixture action %q", fixture.action)
	}
}

func TestNativeLiveMigrationSourceCutover(t *testing.T) {
	fixture := readLiveMigrationFixture(t, "source")
	switch fixture.action {
	case "transfer-failed":
		if err := checkLiveMigrationSourceReady(t.Context(), fixture.input, fixture.journal, fixture.socket, fixture.unit); !errors.Is(err, ErrLiveMigrationTransferFailed) {
			t.Fatalf("a terminal migration failure was not recognized: %v", err)
		}
	case "not-ready", "ready":
		err := checkLiveMigrationSourceReady(t.Context(), fixture.input, fixture.journal, fixture.socket, fixture.unit)
		if fixture.action == "ready" && err != nil {
			t.Fatal(err)
		}
		if fixture.action == "not-ready" && !errors.Is(err, cluster.ErrLiveMigrationNotReady) &&
			!errors.Is(err, ErrLiveMigrationSourceCutover) {
			t.Fatalf("a guest outside the switchover barrier was ready: %v", err)
		}
	case "wrong-invocation", "wrong-operation", "continue", "replay-after-stop", "confirm-without-receipt":
		journal := fixture.journal
		if fixture.action == "confirm-without-receipt" {
			journal = t.TempDir()
		}
		err := continueLiveMigrationSource(t.Context(), fixture.input, journal, fixture.socket, fixture.unit)
		if fixture.action == "wrong-invocation" || fixture.action == "wrong-operation" {
			if !errors.Is(err, ErrLiveMigrationSourceCutover) {
				t.Fatalf("a different invocation or operation advanced the switchover: %v", err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("unknown source cutover fixture action %q", fixture.action)
	}
}

func TestNativeLiveMigrationDestinationActivation(t *testing.T) {
	fixture := readLiveMigrationFixture(t, "target")
	adopted := false
	adopt := func(*qmp) error {
		if fixture.action != "activate" || adopted {
			t.Fatal("the target tried to adopt its definition outside its initial activation")
		}
		// The production callback can run ZFS and persist the adopted
		// definition after confirming the disk over the initial monitor.
		time.Sleep(3500 * time.Millisecond)
		adopted = true
		return nil
	}
	err := resumeLiveMigrationDestination(t.Context(), fixture.input, fixture.journal, fixture.socket, fixture.unit, adopt, func(string) {})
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
