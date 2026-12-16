package inventory

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
	"virtualization-platform/backend/agent"
)

func TestVirtualHostAlerts(t *testing.T) {
	dir := os.Getenv("BBHYPER_VIRTUAL_READINGS")
	if dir == "" {
		t.Skip("requires separate QEMU hosts")
	}
	for _, host := range []string{"BBHLAB-A", "BBHLAB-B"} {
		for _, phase := range []string{"before", "after", "recovered"} {
			raw, err := os.ReadFile(filepath.Join(dir, host+"-"+phase+".json"))
			var hw agent.HostHardware
			if err != nil || json.Unmarshal(raw, &hw) != nil || hw.Serial != host {
				t.Fatalf("missing reading %s %s %v", host, phase, err)
			}
			var snap agent.Snapshot
			snap.Capabilities.HostHardware = &hw
			want := host == "BBHLAB-A" && phase == "after"
			seen := 0
			inputs := 0
			for _, s := range hostSignals(host, snap, time.Now()) {
				if (s.Kind == "host.mains" || s.Kind == "host.supply-missing") && s.Label == "fixture-input" {
					inputs++
					if s.Active != (host == "BBHLAB-B" && phase == "after") || s.Severity != "critical" {
						t.Fatalf("input %s %s %+v", host, phase, s)
					}
				}
				if s.Kind == "raid.degraded" {
					seen++
					if s.Active != want || s.Severity != "critical" {
						t.Fatalf("alarm %s %s %+v", host, phase, s)
					}
				}
			}
			if seen != 1 || inputs != 2 {
				t.Fatal("missing RAID signal", host, phase)
			}
			t.Log(host, phase, "degraded", want)
		}
	}
}
