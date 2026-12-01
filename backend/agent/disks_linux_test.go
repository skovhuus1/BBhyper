package agent

import "testing"

func TestSMARTRequiresExplicitHealth(t *testing.T) {
	passed, failed := true, false
	for _, test := range []struct {
		name   string
		input  string
		status *bool
	}{
		{"passed", `{"smart_status":{"passed":true}}`, &passed},
		{"failed", `{"smartctl":{"exit_status":8},"smart_status":{"passed":false}}`, &failed},
		{"unsupported", `{"smartctl":{"exit_status":2},"product":"Fixture"}`, nil},
		{"standby", `{"smartctl":{"exit_status":3},"power_mode":"STANDBY"}`, nil},
		{"invalid", `{"smart_status":`, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			disk := Disk{Model: "Kernel model", Serial: "Kernel serial"}
			applySMARTReport([]byte(test.input), &disk)
			if (test.status == nil) != (disk.SMART == nil) || (test.status != nil && *test.status != *disk.SMART) {
				t.Fatalf("unexpected SMART report: %+v", disk)
			}
			if disk.Model != "Kernel model" || disk.Serial != "Kernel serial" {
				t.Fatalf("SMART probe erased known identity: %+v", disk)
			}
		})
	}
}
