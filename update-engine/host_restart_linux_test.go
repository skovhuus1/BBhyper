package update

import (
	"context"
	"errors"
	"os"
	"path"
	"testing"
	"time"
)

func TestSnapshotRestoreParticipatesInRebootGuard(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("boot guards require root-owned systemd templates")
	}
	system := testNodeRoot(t)
	guard := "[Unit]\nAssertPathExists=!/" + bootRebootGuard + "\n"
	for _, kind := range []string{"bbhyper-vm@", "bbhyper-container@", "bbhyper-container-job@"} {
		writeNodeFixture(t, system, "etc/systemd/system/"+kind+".service", guard, 0644)
	}
	if err := checkBootGuestGuards(system); err != nil {
		t.Fatalf("older installation without snapshot restore: %v", err)
	}
	unit := "etc/systemd/system/" + snapshotRestoreUnit + ".service"
	writeNodeFixture(t, system, unit, "[Unit]\nDescription=Unguarded restore\n", 0644)
	if err := checkBootGuestGuards(system); err == nil {
		t.Fatal("an unguarded restore template was accepted")
	}
	writeNodeFixture(t, system, unit, guard, 0644)
	if err := checkBootGuestGuards(system); err != nil {
		t.Fatalf("guarded snapshot restore was not accepted: %v", err)
	}
}

func TestHostRestartReceiptRequiresNewBootAfterHandoff(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("host restart state requires Linux root")
	}
	system := testNodeRoot(t)
	if err := system.MkdirAll(path.Dir(hostRestartState), 0700); err != nil {
		t.Fatal(err)
	}
	initial := "56e05bb0-394d-48e9-82bb-53901b169d98"
	after := "6c78c863-e40c-41d9-bc8f-cae39f979220"
	receipt := HostRestartReceipt{HostRestartCommand: HostRestartCommand{OperationID: "8a36dc70-2077-45ea-9b82-a4968a87fe16",
		BootID: initial}, ApprovedAt: time.Now().UTC(), State: "scheduled"}
	if err := saveHostRestart(system, receipt); err != nil {
		t.Fatal(err)
	}
	interrupted, err := observeHostRestart(system, after)
	if err != nil || interrupted == nil || interrupted.State != "failed" {
		t.Fatalf("new boot confirmed a restart that never reached systemd: %+v, %v", interrupted, err)
	}
	receipt.State = "requested"
	if err := saveHostRestart(system, receipt); err != nil {
		t.Fatal(err)
	}
	before, err := observeHostRestart(system, initial)
	if err != nil || before == nil || before.State != "requested" || before.NewBootID != "" {
		t.Fatalf("the authorizing boot appeared completed: %+v, %v", before, err)
	}
	finished, err := observeHostRestart(system, after)
	if err != nil || finished == nil || !finished.Valid() || finished.State != "completed" ||
		finished.NewBootID != after || finished.HostRestartCommand != receipt.HostRestartCommand {
		t.Fatalf("the new boot did not confirm the same operation: %+v, %v", finished, err)
	}
}

func TestOrdinaryHostRestartRespectsOfflineReservations(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("boot update reservations require Linux root")
	}
	system := testNodeRoot(t)
	if err := requireNoUpdateReservation(system); err != nil {
		t.Fatal(err)
	}
	if err := createBootUpdateTrigger(system); err != nil {
		t.Fatal(err)
	}
	if err := requireNoUpdateReservation(system); !errors.Is(err, ErrHostRestartUpdate) {
		t.Fatalf("ordinary restart accepted an installed updater's reservation: %v", err)
	}
	if err := removeBootUpdateTrigger(system); err != nil {
		t.Fatal(err)
	}
	writeNodeFixture(t, system, "etc/system-update", "another updater", 0600)
	if err := requireNoUpdateReservation(system); !errors.Is(err, ErrHostRestartUpdate) {
		t.Fatalf("ordinary restart ignored another updater's reservation: %v", err)
	}
}

func TestHostRestartPersistsHandoffWhenSystemdReplyIsLost(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("host restart state requires Linux root")
	}
	system := testNodeRoot(t)
	if err := system.MkdirAll(path.Dir(hostRestartState), 0700); err != nil {
		t.Fatal(err)
	}
	if err := system.Mkdir("run", 0700); err != nil {
		t.Fatal(err)
	}
	initial := "56e05bb0-394d-48e9-82bb-53901b169d98"
	after := "6c78c863-e40c-41d9-bc8f-cae39f979220"
	receipt := HostRestartReceipt{HostRestartCommand: HostRestartCommand{OperationID: "8a36dc70-2077-45ea-9b82-a4968a87fe16",
		BootID: initial}, ApprovedAt: time.Now().UTC(), State: "scheduled"}
	if err := lockGuestStarts(system, receipt.OperationID); err != nil {
		t.Fatal(err)
	}
	lost := errors.New("shutdown closed the systemd connection")
	err := handoffHostRestart(t.Context(), system, receipt, func(_ context.Context) error {
		saved, err := readHostRestart(system)
		if err != nil || saved == nil || saved.State != "requested" || saved.HostRestartCommand != receipt.HostRestartCommand {
			t.Fatalf("the restart was sent without a durable handoff: %+v, %v", saved, err)
		}
		return lost
	})
	if !errors.Is(err, lost) {
		t.Fatalf("the lost reply was not reported by the helper: %v", err)
	}
	sameBoot, err := observeHostRestart(system, initial)
	if err != nil || sameBoot == nil || sameBoot.State != "requested" {
		t.Fatalf("the lost reply changed the original boot's receipt: %+v, %v", sameBoot, err)
	}
	if guard, err := readMetadata(system, bootRebootGuard, 65); err != nil || string(guard) != receipt.OperationID+"\n" {
		t.Fatalf("the lost reply released the guest startup guard: %q, %v", guard, err)
	}
	restarted, err := observeHostRestart(system, after)
	if err != nil || restarted == nil || restarted.State != "completed" || restarted.NewBootID != after {
		t.Fatalf("the successor boot could not confirm the requested restart: %+v, %v", restarted, err)
	}
}
