package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLinuxStorageFailureAndRecovery(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "iso")
	const agent = "1bf58e21-32f7-44b7-9c4c-fda78319449b"
	missing := storageDirectory(agent, "local", directory).resources[0]
	if missing.Status != "unavailable" || missing.TotalDisk != nil || !ValidID(missing.ExternalID) {
		t.Fatalf("unavailable storage was not reported: %+v", missing)
	}
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	recovered := storageDirectory(agent, "local", directory).resources[0]
	if recovered.Status != "available" || recovered.TotalDisk == nil || recovered.DiskBytes == nil || recovered.ExternalID != missing.ExternalID {
		t.Fatalf("recovered storage did not retain its identifier: %+v", recovered)
	}
}

func TestLinuxMetricCounters(t *testing.T) {
	cpu := readHostCPU("cpu 10 2 3 100 5 1 4 2 7 11\ncpu0 1 2 3 4 5 6 7 8\n")
	if cpu == nil || cpu.Busy != 20 || cpu.Total != 127 || cpu.IOWait == nil || *cpu.IOWait != 5 {
		t.Fatalf("unexpected CPU counters: %+v", cpu)
	}
	cpu = readHostCPU("cpu 10 2 3 100 0 1 4 2")
	if cpu == nil || cpu.IOWait == nil || *cpu.IOWait != 0 {
		t.Fatalf("zero I/O wait must be recorded: %+v", cpu)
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
