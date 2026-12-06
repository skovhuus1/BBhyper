package update

import (
	"errors"
	"os"
	"path"
	"strings"
	"testing"
)

func TestGuestRestartUpdateWitnessRequiresNormalBootAfterInstall(t *testing.T) {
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
	must(system.MkdirAll(path.Dir(bootUpdateRequest), 0700))
	must(system.MkdirAll("run/systemd/generator.early", 0755))
	node := "920aaa92-5746-4eae-a309-f810dea0ba08"
	offline := "a101a42a-0979-4c54-a622-b388ffb2041a"
	normal := "a2f6dbe2-fb3f-4bbf-a013-57b5f6014690"
	request := BootNodeUpdate{PlanID: strings.Repeat("a", 64), Channel: "stable", Version: "1.1.0", State: "rebooting",
		ScheduledBoot: "56e05bb0-394d-48e9-82bb-53901b169d98", OperationID: "8a36dc70-2077-45ea-9b82-a4968a87fe16"}
	writeNodeFixture(t, system, guestRestartNodeID, node+"\n", 0600)
	must(saveBootUpdate(system, request))
	must(createBootUpdateTrigger(system))
	must(lockGuestStarts(system, request.OperationID))
	must(recordGuestRestart(system, request.OperationID, request.ScheduledBoot, guestRestartUpdate))
	expectPending := func(boot string) {
		t.Helper()
		if proof, err := confirmGuestRestart(system, node, boot); err != nil || proof != nil {
			t.Fatalf("an incomplete update published guest evidence: %+v, %v", proof, err)
		}
	}
	expectPending(offline)
	request.State = "installed"
	must(saveBootUpdate(system, request))
	expectPending(offline)
	must(removeBootUpdateTrigger(system))
	target := "run/systemd/generator.early/default.target"
	must(system.Symlink("/usr/lib/systemd/system/system-update.target", target))
	expectPending(offline)
	must(system.Remove(target))
	must(system.Symlink("/usr/lib/systemd/system/multi-user.target", target))
	proof, err := confirmGuestRestart(system, node, normal)
	if err != nil || proof == nil || !proof.Valid() || proof.Kind != guestRestartUpdate ||
		proof.OldBootID != request.ScheduledBoot || proof.NewBootID != normal || proof.OperationID != request.OperationID {
		t.Fatalf("the normal boot could not confirm the updated host's evidence: %+v, %v", proof, err)
	}
	expectPending(offline)
}

func TestBootUpdateReplayCannotRearmAfterCancellation(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("boot update control requires Linux root")
	}
	system := testNodeRoot(t)
	if err := validateNodeParent(system, bootUpdateRequest, true, false); err != nil {
		t.Fatal(err)
	}
	operation := BootNodeCommand{Action: "schedule", PlanID: strings.Repeat("a", 64), Revision: ObserveBootNode(nil).Revision,
		OperationID: "6f703da3-1d3d-4c72-80e9-186d42f77363", Channel: "stable"}
	pending := BootNodeUpdate{PlanID: operation.PlanID, Channel: operation.Channel, State: "scheduled", Version: "1.1.0",
		ScheduledBoot: "7b81aa93-d79a-40e9-a85b-55d8bb4bb570", OperationID: operation.OperationID}
	if err := saveBootUpdate(system, pending); err != nil {
		t.Fatal(err)
	}
	observed, err := readBootNodeStatus(system)
	if err != nil || observed == nil || observed.State != "not_scheduled" || operation.MatchesResult(*observed) {
		t.Fatalf("an interrupted reservation matched a completed schedule: %+v, %v", observed, err)
	}
	if err := createBootUpdateTrigger(system); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if replay, err := controlBootNodeUpdate(ctx, system, operation); err != nil || replay != pending {
		t.Fatalf("schedule replay lost the original reservation: %+v, %v", replay, err)
	}
	cancel := BootNodeCommand{Action: "cancel", PlanID: pending.PlanID, Revision: ObserveBootNode(&pending).Revision,
		OperationID: "acff34c3-2721-498d-a92c-6cb34fa5b58c"}
	receipt, err := controlBootNodeUpdate(ctx, system, cancel)
	if err != nil || !cancel.MatchesResult(receipt) {
		t.Fatalf("cancel did not record its receipt: %+v, %v", receipt, err)
	}
	if replay, err := controlBootNodeUpdate(ctx, system, cancel); err != nil || replay != receipt {
		t.Fatalf("cancel replay changed the receipt: %+v, %v", replay, err)
	}
	if _, err := controlBootNodeUpdate(ctx, system, operation); !errors.Is(err, ErrBootUpdateChanged) {
		t.Fatalf("an old schedule could re-arm the canceled update: %v", err)
	}
	if _, exists, err := bootUpdateTrigger(system); err != nil || exists {
		t.Fatalf("a reservation survived cancellation: %t, %v", exists, err)
	}
}

func TestBootRebootGuardOwnership(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("restart guards require Linux root")
	}
	system := testNodeRoot(t)
	if err := validateNodeParent(system, bootRebootGuard, true, false); err != nil {
		t.Fatal(err)
	}
	const first = "8e4fff72-e72d-4ed8-b667-ab3931d92803"
	const second = "611c4ce9-fdc0-4be8-8bc0-ccc17cb10a8f"
	for range 2 {
		if err := lockGuestStarts(system, first); err != nil {
			t.Fatal(err)
		}
	}
	if err := lockGuestStarts(system, second); err == nil {
		t.Fatal("an unrelated restart acquired the guest guard")
	}
	if err := releaseGuestStarts(system, second); err == nil {
		t.Fatal("an unrelated restart removed the guest guard")
	}
	if err := releaseGuestStarts(system, first); err != nil {
		t.Fatal(err)
	}
	if _, err := system.Lstat(bootRebootGuard); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the restart left a guest guard in place: %v", err)
	}
}

func TestBootUpdateReservationOwnership(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("offline trigger protections require Linux root")
	}
	system := testNodeRoot(t)
	if err := system.Symlink("/var/lib/unrelated", bootUpdateTriggerPath); err != nil {
		t.Fatal(err)
	}
	if err := removeBootUpdateTrigger(system); err == nil {
		t.Fatal("foreign updater lost its boot reservation")
	}
	if target, err := system.Readlink(bootUpdateTriggerPath); err != nil || target != "/var/lib/unrelated" {
		t.Fatalf("foreign reservation changed: %q, %v", target, err)
	}
	if err := system.Remove(bootUpdateTriggerPath); err != nil {
		t.Fatal(err)
	}
	if err := createBootUpdateTrigger(system); err != nil {
		t.Fatal(err)
	}
	if owned, exists, err := bootUpdateTrigger(system); err != nil || !owned || !exists {
		t.Fatalf("BBHyper reservation was not recognized: %t, %t, %v", owned, exists, err)
	}
	if err := removeBootUpdateTrigger(system); err != nil {
		t.Fatal(err)
	}
}

func TestBootUpdateRequiresNewBoot(t *testing.T) {
	id, err := currentBootID()
	if err != nil {
		t.Fatal(err)
	}
	if err := requireSystemUpdateBoot(t.Context(), id); err == nil {
		t.Fatal("an update could apply to its scheduling boot")
	}
}
