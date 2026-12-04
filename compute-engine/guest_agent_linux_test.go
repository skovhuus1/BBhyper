package compute

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNativeGuestAgentChannel(t *testing.T) {
	image := os.Getenv("BBHYPER_TEST_RESTORE_GUEST")
	if image == "" {
		t.Skip("requires the Linux guest-agent fixture")
	}
	t.Run("with isolated network", func(t *testing.T) { testNativeGuestAgentChannel(t, image, true) })
	t.Run("without a network device", func(t *testing.T) { testNativeGuestAgentChannel(t, image, false) })
}

func testNativeGuestAgentChannel(t *testing.T, image string, network bool) {
	t.Helper()
	ctx, stop := context.WithTimeout(t.Context(), 65*time.Second)
	defer stop()
	paths, err := os.MkdirTemp("", "bbh-ga-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(paths)
	disk, monitor := filepath.Join(paths, "disk.qcow2"), filepath.Join(paths, "qmp.sock")
	if output, err := exec.CommandContext(ctx, imageTool, "create", "-f", "qcow2", disk, "64M").CombinedOutput(); err != nil {
		t.Fatalf("create fixture guest disk: %v: %s", err, output)
	}
	vm := Definition{Version: Version, ID: NewID(), Name: "Guest agent fixture",
		VCPUs: 1, MemoryMiB: 384, DiskGiB: 1}
	original, err := qemuArguments(vm, disk, monitor, image, "tcg")
	if err != nil || strings.Contains(strings.Join(original, " "), "org.qemu.guest_agent.0") {
		t.Fatalf("an existing VM acquired another virtual device: %v, %v", original, err)
	}
	vm.GuestAgentEnabled = true
	args, err := qemuArguments(vm, disk, monitor, image, "tcg")
	if err != nil {
		t.Fatal(err)
	}
	// Give the fixture a NIC with an isolated user network. The production
	// guest-agent connection still uses its private virtio serial channel.
	if network {
		nic := slices.Index(args, "-nic")
		if nic < 0 {
			t.Fatalf("could not select the fixture NIC in %v", args)
		}
		args[nic+1] = "user,model=virtio-net-pci,restrict=on"
	}
	guest, err := startQEMU(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = guest.Process.Kill()
		_ = guest.Wait()
	}()
	deadline := time.Now().Add(45 * time.Second)
	for {
		report, err := readGuestAgent(ctx, vm, monitor, true)
		if err == nil && report.State == GuestAgentResponsive {
			if !report.Valid(vm.ID) || !report.AddressesKnown {
				t.Fatalf("QEMU Guest Agent did not provide a valid address observation: %+v", report)
			}
			if network && !slices.Contains(report.Addresses, "192.0.2.15/24") {
				t.Fatalf("QEMU Guest Agent did not provide the fixture address: %+v", report)
			}
			if !network && len(report.Addresses) != 0 {
				t.Fatalf("a guest without a network device reported usable addresses: %+v", report)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("QEMU Guest Agent did not become responsive: %+v, %v", report, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err := Apply(ctx, monitor, "pause"); err != nil {
		t.Fatal(err)
	}
	report, err := readGuestAgent(ctx, vm, monitor, true)
	if err != nil || report.State != GuestAgentInactive || !report.Valid(vm.ID) || len(report.Addresses) != 0 {
		t.Fatalf("a paused VM retained live guest-agent status: %+v, %v", report, err)
	}
	vm.GuestAgentEnabled = false
	report, err = readGuestAgent(ctx, vm, monitor, true)
	if err != nil || report.State != GuestAgentDisabled || !report.Valid(vm.ID) {
		t.Fatalf("a VM with a disabled guest-agent channel was probed: %+v, %v", report, err)
	}
}

func TestGuestAgentReportRejectsUnboundAddresses(t *testing.T) {
	vm := NewID()
	report := GuestAgentReport{VMID: vm, State: GuestAgentResponsive, AddressesKnown: true, Addresses: []string{"192.0.2.15/24"}}
	if !report.Valid(vm) || report.Valid(NewID()) {
		t.Fatal("address report was not bound to the selected guest")
	}
	report.Addresses = append(report.Addresses, "127.0.0.1/8")
	if report.Valid(vm) {
		t.Fatal("address report exposed a loopback address")
	}
}
