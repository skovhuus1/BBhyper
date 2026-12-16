package inventory

import (
	"testing"
	"time"

	"virtualization-platform/backend/agent"
)

func TestControllerDegradationAndRecovery(t *testing.T) {
	for _, state := range []string{"offline", "degraded", "missing", "optimal"} {
		var snap agent.Snapshot
		if state != "missing" {
			snap.Capabilities.HostHardware = &agent.HostHardware{RAID: []agent.RAIDReading{{Name: "C1/DG2/VD4", State: state, Level: "RAID5"}}}
		}
		count := 0
		for _, signal := range hostSignals("host", snap, time.Now()) {
			if signal.Kind != "raid.degraded" {
				continue
			}
			count++
			if signal.Active != (state != "optimal") || signal.Severity != "critical" {
				t.Fatalf("status %s %+v", state, signal)
			}
		}
		if state == "missing" && count != 0 || state != "missing" && count != 1 {
			t.Fatalf("state %s produced %d signals", state, count)
		}
	}
}
