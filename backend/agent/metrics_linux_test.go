package agent

import (
	"path/filepath"
	"testing"
)

func TestLinuxMetricCounters(t *testing.T) {
	cpu := readHostCPU("cpu 10 2 3 100 5 1 4 2 7 11\ncpu0 1 2 3 4 5 6 7 8\n")
	if cpu == nil || cpu.Busy != 20 || cpu.Total != 127 {
		t.Fatalf("unexpected CPU counters: %+v", cpu)
	}
	disk := readGroupDisk("8:0 rbytes=1024 wbytes=4096 rios=1 wios=2\n8:16 rbytes=512 wbytes=0 rios=1 wios=0")
	if disk == nil || disk.Input != 1536 || disk.Output != 4096 {
		t.Fatalf("unexpected disk counters: %+v", disk)
	}
	network := parseNetworkDevices("lo: 512 0 0 0 0 0 0 0 512 0 0 0 0 0 0 0\neth0: 128 0 0 0 0 0 0 0 64 0 0 0 0 0 0 0")
	if network == nil || network.Input != 128 || network.Output != 64 {
		t.Fatalf("unexpected network counters: %+v", network)
	}
	want := filepath.Join(cgroupRoot, "lxc.payload.guest")
	if got := containerCgroup("0::/lxc.payload.guest/init.scope", "guest"); got != want {
		t.Fatalf("expected container payload cgroup %q, got %q", want, got)
	}
	if got := containerCgroup("0::/system.slice", "system.slice"); got != "" {
		t.Fatalf("a host cgroup was attributed to the container: %q", got)
	}
}
