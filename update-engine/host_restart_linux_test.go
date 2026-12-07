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
	node := "920aaa92-5746-4eae-a309-f810dea0ba08"
	writeNodeFixture(t, system, guestRestartNodeID, node+"\n", 0600)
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
		journal, err := readGuestRestart(system)
		if err != nil || journal.Pending == nil || journal.Pending.OperationID != receipt.OperationID ||
			journal.Pending.OldBootID != initial || journal.Pending.NodeID != node || journal.Confirmed != nil {
			t.Fatalf("systemd received the restart before the pending guest evidence was saved: %+v, %v", journal, err)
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
	for _, invalid := range [][2]string{{node, initial}, {"0449924d-cbde-4e3d-b152-75dd4745d35d", after}} {
		if proof, err := confirmGuestRestart(system, invalid[0], invalid[1]); err != nil || proof != nil {
			t.Fatalf("a different node or the old boot claimed the restart evidence: %+v, %v", proof, err)
		}
	}
	proof, err := confirmGuestRestart(system, node, after)
	if err != nil || proof == nil || !proof.Valid() || proof.OldBootID != initial || proof.NewBootID != after ||
		proof.OperationID != receipt.OperationID || proof.Kind != guestRestartDirect {
		t.Fatalf("the guest restart evidence did not match the confirmed host restart: %+v, %v", proof, err)
	}
	if replay, err := confirmGuestRestart(system, node, after); err != nil || replay == nil || *replay != *proof {
		t.Fatalf("the successor boot lost its recorded evidence: %+v, %v", replay, err)
	}
	if third, err := confirmGuestRestart(system, node, "f3a5bb78-5679-4bab-9b41-09caec78996c"); err != nil || third != nil {
		t.Fatalf("an unrelated later boot reused the restart evidence: %+v, %v", third, err)
	}
}

func TestHostRestartDoesNotRequestSystemdWithoutHAGuard(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("host restart state requires Linux root")
	}
	system := testNodeRoot(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(system.MkdirAll(path.Dir(hostRestartState), 0700))
	must(system.Mkdir("run", 0700))
	writeNodeFixture(t, system, guestRestartNodeID, "920aaa92-5746-4eae-a309-f810dea0ba08\n", 0600)
	must(system.MkdirAll(path.Dir(guestRestartHeartbeatUnit), 0755))
	must(system.Symlink("../bbh-ha-heartbeat.service", guestRestartHeartbeatUnit))

	boot, err := currentBootID()
	must(err)
	otherBoot := "56e05bb0-394d-48e9-82bb-53901b169d98"
	if otherBoot == boot {
		otherBoot = "6c78c863-e40c-41d9-bc8f-cae39f979220"
	}
	operation := "8a36dc70-2077-45ea-9b82-a4968a87fe16"
	receipt := HostRestartReceipt{HostRestartCommand: HostRestartCommand{OperationID: operation, BootID: otherBoot},
		ApprovedAt: time.Now().UTC(), State: "scheduled"}
	must(lockGuestStarts(system, operation))
	if err := handoffHostRestart(t.Context(), system, receipt, func(context.Context) error {
		t.Fatal("systemd received a reboot request without a quorum reservation")
		return nil
	}); err == nil {
		t.Fatal("the unconfirmed quorum reservation did not block the restart")
	}
	saved, err := readHostRestart(system)
	if err != nil || saved == nil || saved.State != "failed" || saved.Code != "host_restart_ha_guard" {
		t.Fatalf("the refusal was not recorded for the host restart task: %+v, %v", saved, err)
	}
	journal, err := readGuestRestart(system)
	if err != nil || journal.Pending != nil {
		t.Fatalf("the rejected reboot left usable restart evidence: %+v, %v", journal, err)
	}
	if _, err := system.Lstat(bootRebootGuard); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the rejected reboot kept the guest startup guard: %v", err)
	}
}

func TestGuestRestartRevokesEvidenceBeforeReleasingGuard(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("guest restart evidence requires Linux root")
	}
	system := testNodeRoot(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(system.MkdirAll(path.Dir(guestRestartState), 0700))
	must(system.Mkdir("run", 0700))
	node := "920aaa92-5746-4eae-a309-f810dea0ba08"
	operation := "8a36dc70-2077-45ea-9b82-a4968a87fe16"
	boot := "56e05bb0-394d-48e9-82bb-53901b169d98"
	writeNodeFixture(t, system, guestRestartNodeID, node+"\n", 0600)
	if err := recordGuestRestart(system, operation, boot, guestRestartDirect); err == nil {
		t.Fatal("guest restart evidence was saved without a startup guard")
	}
	must(lockGuestStarts(system, operation))
	must(recordGuestRestart(system, operation, boot, guestRestartDirect))
	must(system.Chmod(guestRestartState, 0644))
	if err := releaseGuestStarts(system, operation); err == nil {
		t.Fatal("guest starts were released with an untrusted pending journal")
	}
	guard, err := readMetadata(system, bootRebootGuard, 65)
	if err != nil || string(guard) != operation+"\n" {
		t.Fatalf("the startup guard was lost: %q, %v", guard, err)
	}
	must(system.Chmod(guestRestartState, 0600))
	must(releaseGuestStarts(system, operation))
	journal, err := readGuestRestart(system)
	if err != nil || journal.Pending != nil {
		t.Fatalf("the released guard still had pending guest evidence: %+v, %v", journal, err)
	}
	if _, err := system.Lstat(bootRebootGuard); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the safely revoked operation kept its guard: %v", err)
	}
}
