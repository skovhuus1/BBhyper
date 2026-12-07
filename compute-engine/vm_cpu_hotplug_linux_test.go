package compute

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeVMCPUHotplug(t *testing.T) {
	kernel, initrd := os.Getenv("BBHYPER_TEST_CPU_HOTPLUG_KERNEL"), os.Getenv("BBHYPER_TEST_CPU_HOTPLUG_INITRD")
	if kernel == "" || initrd == "" {
		t.Skip("requires a Linux kernel and a guest initramfs that reports its online CPUs")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	defer cancel()
	vm := Definition{Version: Version, ID: NewID(), Name: "CPU hotplug probe",
		VCPUs: 1, CPUHotplugCapacity: 3, MemoryMiB: 384, DiskGiB: 1}
	current := runHardwareHotplugProbe(t, ctx, vm, kernel, initrd, "", func(socket string, serial *bufio.Scanner) string {
		before := waitHotplugGuestCPU(t, serial, "0")
		expanded := vm
		expanded.VCPUs = 3
		for attempt := 0; attempt < 2; attempt++ {
			if err := applyLiveCPUHotplug(ctx, socket, expanded); err != nil {
				t.Fatalf("attach or confirm the saved vCPUs: %v", err)
			}
		}
		if after := waitHotplugGuestCPU(t, serial, "0-2"); after != before {
			t.Fatalf("CPU attachment rebooted the guest: %s vs %s", before, after)
		}
		if observed, err := readState(ctx, socket, runtimeObservation{vcpus: true}); err != nil || observed.ActualVCPUs != 3 {
			t.Fatalf("the running count did not reflect the extra vCPUs: %+v, %v", observed, err)
		}
		if err := applyLiveCPUHotplug(ctx, socket, vm); !errors.Is(err, ErrCPUHotplugConflict) {
			t.Fatalf("an expansion request changed the count downwards: %v", err)
		}
		return before
	})
	vm.VCPUs = 3
	runHardwareHotplugProbe(t, ctx, vm, kernel, initrd, "", func(_ string, serial *bufio.Scanner) string {
		if boot := waitHotplugGuestCPU(t, serial, "0-2"); boot == current {
			t.Fatal("expected a fresh boot with the saved CPU count")
		}
		return ""
	})
	t.Log("BBHYPER_VM_LIVE_CPU_OK Linux onlined two added vCPUs without restarting and booted with all three")
}

func runHardwareHotplugProbe(t *testing.T, ctx context.Context, vm Definition, kernel, initrd, options string, check func(string, *bufio.Scanner) string) string {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	work := t.TempDir()
	socket, disk := filepath.Join(work, "qmp.sock"), filepath.Join(work, "root.qcow2")
	if output, err := exec.CommandContext(ctx, imageTool, "create", "-q", "-f", "qcow2", disk, "1G").CombinedOutput(); err != nil {
		t.Fatalf("create probe disk: %v: %s", err, output)
	}
	args, err := qemuArguments(vm, disk, socket, "", "kvm")
	if err != nil {
		t.Fatal(err)
	}
	args = append(args, "-kernel", kernel, "-initrd", initrd,
		"-append", "rdinit=/init console=ttyS0 loglevel=4 panic=-1 "+options)
	process, err := startQEMU(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		_ = process.Wait()
	}()
	serial := waitGuestProbeSerial(t, ctx, serialSocketForMonitor(socket))
	defer serial.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = serial.SetReadDeadline(deadline)
	}
	return check(socket, bufio.NewScanner(serial))
}

func waitHotplugGuestCPU(t *testing.T, serial *bufio.Scanner, online string) string {
	t.Helper()
	for serial.Scan() {
		line := strings.Fields(serial.Text())
		if len(line) == 3 && line[0] == "BBHYPER_HOTPLUG_CPUS" && ValidID(line[1]) && line[2] == online {
			return line[1]
		}
	}
	t.Fatalf("Linux guest did not report online vCPUs %q: %v", online, serial.Err())
	return ""
}
