package compute

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestNativeSystemdVMCPUPolicy(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_CPU_POLICY") != "1" {
		t.Skip("requires a disposable systemd host with cgroup v2")
	}
	if os.Geteuid() != 0 || !CPUControllerAvailable() {
		t.Fatal("cgroup v2 CPU controller and root are required")
	}
	if unit := os.Getenv("BBHYPER_TEST_CPU_POLICY_UNIT"); unit != "" {
		quota, err := strconv.ParseUint(os.Getenv("BBHYPER_TEST_CPU_POLICY_QUOTA"), 10, 32)
		if err != nil {
			t.Fatal(err)
		}
		weight := uint16(250)
		if quota == 0 {
			weight = 100
		}
		if err := applyMemoryPolicy(t.Context(), unit, Reservation{MemoryMinMiB: 16, MemoryLowMiB: 32, MemoryMaxMiB: 128}); err != nil {
			t.Fatal(err)
		}
		if err := applyCPUPolicy(t.Context(), unit, CPUPolicy{Weight: weight, QuotaPercent: uint32(quota)}); err != nil {
			t.Fatal(err)
		}
		return
	}

	binary, err := os.Executable()
	if err != nil || strings.ContainsAny(binary, " \t\n\"\\") {
		t.Fatalf("invalid test executable path for systemd: %q, %v", binary, err)
	}
	for _, quota := range []uint32{75, 0} {
		t.Run(fmt.Sprintf("quota_%d", quota), func(t *testing.T) {
			id := NewID()
			unit := "bbh-cpu-policy-" + id + ".service"
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if output, err := exec.CommandContext(ctx, "systemctl", "stop", unit).CombinedOutput(); err != nil {
					t.Errorf("stop %s: %v: %s", unit, err, output)
				}
			})
			preflight := fmt.Sprintf("ExecStartPre=+/usr/bin/env BBHYPER_TEST_CPU_POLICY=1 BBHYPER_TEST_CPU_POLICY_UNIT=%s BBHYPER_TEST_CPU_POLICY_QUOTA=%d %s -test.run=^TestNativeSystemdVMCPUPolicy$", unit, quota, binary)
			output, err := exec.CommandContext(t.Context(), "systemd-run", "--quiet", "--collect", "--unit="+unit,
				"--property=Type=exec", "--property=CPUAccounting=yes", "--property=RuntimeMaxSec=20s",
				"--property=StandardOutput=null", "--property="+preflight, "/usr/bin/yes").CombinedOutput()
			if err != nil {
				log, _ := exec.CommandContext(t.Context(), "journalctl", "--no-pager", "-n", "14", "--unit", unit).CombinedOutput()
				t.Fatalf("VM unit setup: %v: %s\n%s", err, output, log)
			}
			group, err := exec.CommandContext(t.Context(), "systemctl", "show", "--property=ControlGroup", "--value", unit).Output()
			if err != nil || filepath.Base(strings.TrimSpace(string(group))) != unit {
				t.Fatalf("unexpected test cgroup %q: %v", group, err)
			}
			root := filepath.Join("/sys/fs/cgroup", strings.TrimSpace(string(group)))
			value, err := os.ReadFile(filepath.Join(root, "cpu.max"))
			if err != nil || !cpuQuotaMatches(string(value), quota) {
				t.Fatalf("cpu.max = %q for cap %d: %v", value, quota, err)
			}
			if quota == 0 {
				return
			}
			for range 30 {
				stats, err := os.ReadFile(filepath.Join(root, "cpu.stat"))
				if err != nil {
					t.Fatal(err)
				}
				for line := range strings.SplitSeq(string(stats), "\n") {
					if value, ok := strings.CutPrefix(line, "nr_throttled "); ok && value != "0" {
						t.Logf("kernel observed %s throttled scheduling periods", value)
						return
					}
				}
				time.Sleep(100 * time.Millisecond)
			}
			t.Fatal("CPU-bound process was never throttled")
		})
	}
}
