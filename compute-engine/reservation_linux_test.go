package compute

import (
	"context"
	"fmt"
	"golang.org/x/sys/unix"
	"os"
	"strings"
	"testing"
	"time"
)

func TestReservationBudget(t *testing.T) {
	d := Definition{ID: NewID(), VCPUs: 2, MemoryMiB: 256, Reservation: Reservation{CPUs: "0,1", Nodes: "0", MemoryMinMiB: 128, MemoryLowMiB: 192, MemoryMaxMiB: 512}}
	if err := d.Reservation.validate(d); err != nil {
		t.Fatal(err)
	}
	if checkReservations(d, nil, 127) == nil || checkReservations(d, []Definition{d}, 1024) == nil {
		t.Fatal("overbooking accepted")
	}
	for _, bad := range []string{"1,1", "1", "-1,2", "0,10000"} {
		d.Reservation.CPUs = bad
		if d.Reservation.validate(d) == nil {
			t.Fatal(bad)
		}
	}
}

func TestNativeReservation(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_CPU_POLICY") != "1" {
		t.Skip("requires disposable NUMA host")
	}
	var allowed unix.CPUSet
	if err := unix.SchedGetaffinity(0, &allowed); err != nil {
		t.Fatal(err)
	}
	cpu := -1
	for i := range 1024 {
		if allowed.IsSet(i) {
			if _, err := os.Stat(fmt.Sprintf("/sys/devices/system/cpu/cpu%d/node0", i)); err == nil {
				cpu = i
				break
			}
		}
	}
	if cpu < 0 {
		t.Fatal("missing node 0 CPU")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	socket := t.TempDir() + "/qmp"
	d := Definition{ID: NewID(), VCPUs: 1, MemoryMiB: 128, Reservation: Reservation{CPUs: fmt.Sprint(cpu), Nodes: "0"}}
	args, err := numaArguments([]string{"-accel", "tcg", "-nodefaults", "-display", "none", "-m", "128", "-S", "-qmp", "unix:" + socket + ",server=on,wait=off"}, d)
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := startQEMU(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	for range 60 {
		err = pinThreads(ctx, socket, d.Reservation)
		if err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/numa_maps", cmd.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if strings.Contains(line, "bind:0") && strings.Contains(line, "N0=32768") {
			t.Log(line)
			return
		}
	}
	t.Fatal("no 128 MiB binding on node zero")
}
