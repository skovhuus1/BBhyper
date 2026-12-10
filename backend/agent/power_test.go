package agent

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"virtualization-platform/compute-engine"
)

func TestPowerReceiptSurvivesLostReply(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".power")
	vm, other := compute.NewID(), compute.NewID()
	var current string
	var changes int
	observe := func(context.Context, string) (string, error) { return current, nil }
	change := func(_ context.Context, _ string, action compute.PowerAction, _ func()) (string, error) {
		changes++
		current = action.Target()
		if action == compute.PowerReboot || action == compute.PowerPause {
			return "", compute.ErrPowerUnknown
		}
		return current, nil
	}
	request := func(vm string, input PowerInput, state, reason string) {
		t.Helper()
		result, err := powerWithReceipt(t.Context(), dir, vm, input, observe, change)
		if reason != "" {
			var failure VMError
			if !errors.As(err, &failure) || failure.Code != reason {
				t.Fatalf("wanted reason %s, got %v", reason, err)
			}
			return
		}
		if err != nil || result.ID != vm || result.State != state {
			t.Fatalf("wanted result %s, got %+v and %v", state, result, err)
		}
	}
	start := PowerInput{OperationID: compute.NewID(), Action: compute.PowerStart}
	request(vm, start, "running", "")
	request(vm, start, "running", "")
	request(other, start, "", "vm_power_conflict")
	changed := start
	changed.Action = compute.PowerForceStop
	request(vm, changed, "", "vm_power_conflict")
	reboot := PowerInput{OperationID: compute.NewID(), Action: compute.PowerReboot}
	request(vm, reboot, "", "vm_power_unknown")
	request(vm, reboot, "", "vm_power_unknown")
	pause := PowerInput{OperationID: compute.NewID(), Action: compute.PowerPause}
	request(vm, pause, "", "vm_power_unknown")
	request(vm, pause, "suspended", "")
	if changes != 3 {
		t.Fatalf("same operation caused repeated power actions: %d dispatches", changes)
	}
}
