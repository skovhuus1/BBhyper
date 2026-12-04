//go:build linux

package compute

import (
	"context"
	"errors"
	"testing"
)

func TestProtectedVMDisallowsOperatorPowerActions(t *testing.T) {
	dir := t.TempDir()
	vm := Definition{Version: Version, ID: NewID(), Name: "Protected guest", VCPUs: 1, MemoryMiB: 384, DiskGiB: 1,
		Protection: VMProtection{Shutdown: true}}
	if err := Save(dir, vm); err != nil {
		t.Fatal(err)
	}
	for _, action := range []PowerAction{PowerShutdown, PowerForceStop, PowerReboot} {
		if _, err := changePowerWithDefinition(t.Context(), dir, vm.ID, action, func(context.Context, string, PowerAction) (string, error) {
			t.Fatalf("protected action %s reached the runtime", action)
			return "", nil
		}); !errors.Is(err, ErrShutdownProtected) {
			t.Errorf("protected %s returned %v", action, err)
		}
	}
	called := 0
	apply := func(_ context.Context, _ string, action PowerAction) (string, error) {
		called++
		return action.Target(), nil
	}
	if state, err := changePowerWithDefinition(t.Context(), dir, vm.ID, PowerPause, apply); err != nil || state != "paused" || called != 1 {
		t.Fatalf("protection interfered with pause: %q, %v, %d calls", state, err, called)
	}
	vm.Protection.Shutdown = false
	if err := CommitEdit(dir, vm); err != nil {
		t.Fatal(err)
	}
	if state, err := changePowerWithDefinition(t.Context(), dir, vm.ID, PowerShutdown, apply); err != nil || state != "stopped" || called != 2 {
		t.Fatalf("shutdown was not restored after removal: %q, %v, %d calls", state, err, called)
	}
}
