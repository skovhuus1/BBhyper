package update

import (
	"os"
	"testing"
)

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
