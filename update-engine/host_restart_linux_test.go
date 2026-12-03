package update

import (
	"errors"
	"os"
	"path"
	"testing"
	"time"
)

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
