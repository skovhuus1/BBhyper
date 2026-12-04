package compute

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestNativeQEMUCPUTopology(t *testing.T) {
	iso := os.Getenv("BBHYPER_TEST_RESTORE_GUEST")
	if iso == "" {
		t.Skip("requires an isolated QEMU runner")
	}
	for name, topology := range map[string]CPUTopology{"two sockets": {Sockets: 2, Cores: 3, Threads: 1},
		"SMT": {Sockets: 1, Cores: 2, Threads: 2}} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			dir, err := os.MkdirTemp("", "bbh-cpu-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(dir)
			disk, socket := filepath.Join(dir, "disk.qcow2"), filepath.Join(dir, "qmp.sock")
			if output, err := exec.CommandContext(ctx, imageTool, "create", "-f", "qcow2", disk, "1G").CombinedOutput(); err != nil {
				t.Fatalf("create test disk: %v: %s", err, output)
			}
			vm := Definition{Version: Version, ID: NewID(), Name: "CPU topology fixture", VCPUs: uint(topology.Count()),
				CPUTopology: topology, MemoryMiB: 384, DiskGiB: 1, GuestAgentEnabled: true}
			// This fixture verifies the exposed topology with a serial TCG scheduler.
			// Debian's multi-threaded TCG has intermittently aborted during guest boot.
			args, err := qemuArguments(vm, disk, socket, iso, "tcg,thread=single")
			if err != nil {
				t.Fatal(err)
			}
			guest, err := startQEMU(ctx, append(args, "-S"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = guest.Process.Kill(); _ = guest.Wait() }()
			type location struct {
				Socket uint16 `json:"socket-id"`
				Core   uint16 `json:"core-id"`
				Thread uint16 `json:"thread-id"`
			}
			var cpus []struct {
				Props *location `json:"props"`
			}
			for wait := 0; wait < 20; wait++ {
				err = withMonitor(ctx, socket, func(monitor *qmp) error { return monitor.call("query-cpus-fast", &cpus) })
				if err == nil {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
			if err != nil || len(cpus) != int(vm.VCPUs) {
				t.Fatalf("VM reported %d vCPUs instead of %d: %v", len(cpus), vm.VCPUs, err)
			}
			seen := make(map[location]bool, len(cpus))
			for _, cpu := range cpus {
				if cpu.Props == nil || cpu.Props.Socket >= topology.Sockets || cpu.Props.Core >= topology.Cores ||
					cpu.Props.Thread >= topology.Threads || seen[*cpu.Props] {
					t.Fatalf("QEMU reported an unexpected CPU location: %+v", cpu.Props)
				}
				seen[*cpu.Props] = true
			}
			if err := Apply(ctx, socket, "resume"); err != nil {
				t.Fatal(err)
			}
			for ctx.Err() == nil {
				report, err := readGuestAgent(ctx, vm, socket, false)
				if err == nil && report.State == GuestAgentResponsive {
					break
				}
				time.Sleep(200 * time.Millisecond)
			}
			if ctx.Err() != nil {
				t.Fatal("the Linux topology fixture did not boot")
			}
			const check = `set -eu
				bb=/bin/busybox
				$bb cat /sys/devices/system/cpu/cpu0/topology/thread_siblings_list
				$bb cat /sys/devices/system/cpu/cpu[0-9]*/topology/physical_package_id | $bb sort -u | $bb wc -l`
			var observed []string
			if err := withGuestAgent(ctx, guestAgentSocket(socket), func(agent *guestAgent) error {
				var started struct {
					PID int `json:"pid"`
				}
				if err := agent.call("guest-exec", map[string]any{"path": "/bin/sh", "arg": []string{"-c", check}, "capture-output": true}, &started); err != nil {
					return err
				}
				for ctx.Err() == nil {
					var status struct {
						Exited bool   `json:"exited"`
						Code   int    `json:"exitcode"`
						Output []byte `json:"out-data"`
						Error  []byte `json:"err-data"`
					}
					if err := agent.call("guest-exec-status", map[string]int{"pid": started.PID}, &status); err != nil {
						return err
					}
					if status.Exited {
						if status.Code != 0 {
							t.Errorf("the Linux topology probe failed with %d: %s", status.Code, status.Error)
						}
						observed = strings.Fields(string(status.Output))
						return nil
					}
					time.Sleep(50 * time.Millisecond)
				}
				return ctx.Err()
			}); err != nil {
				t.Fatalf("the Linux guest did not observe the selected CPU topology: %v", err)
			}
			siblings := "0"
			if topology.Threads > 1 {
				siblings += "-" + strconv.Itoa(int(topology.Threads-1))
			}
			expected := []string{siblings, strconv.Itoa(int(topology.Sockets))}
			if !slices.Equal(observed, expected) {
				t.Fatalf("Linux CPU siblings and sockets reported %q, want %q", observed, expected)
			}
			t.Logf("QEMU and the Linux guest confirmed %d sockets, %d cores per socket, %d threads per core", topology.Sockets, topology.Cores, topology.Threads)
		})
	}
}
