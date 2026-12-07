package compute

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"virtualization-platform/network-engine"
)

func TestNativeQEMUNetworkHotplugTopology(t *testing.T) {
	kernel := os.Getenv("BBHYPER_TEST_NIC_HOTPLUG_KERNEL")
	initrd := os.Getenv("BBHYPER_TEST_NIC_HOTPLUG_INITRD")
	if kernel == "" || initrd == "" {
		t.Skip("requires a Linux kernel and a guest initramfs that reports its network devices")
	}
	work := t.TempDir()
	socket := filepath.Join(work, "qmp.sock")
	disk := filepath.Join(work, "disk.qcow2")
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, imageTool, "create", "-q", "-f", "qcow2", disk, "1G").CombinedOutput(); err != nil {
		t.Fatalf("create probe disk: %v: %s", err, output)
	}
	vm := Definition{Version: Version, ID: NewID(), Name: "Network hotplug probe",
		VCPUs: 1, MemoryMiB: 384, DiskGiB: 1, NetworkHotplug: true}
	args, err := qemuArguments(vm, disk, socket, "", "kvm")
	if err != nil {
		t.Fatal(err)
	}
	args = append(args, "-kernel", kernel, "-initrd", initrd,
		"-append", "rdinit=/init console=ttyS0 loglevel=4 panic=-1")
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
	probe := bufio.NewScanner(serial)
	before := waitHotplugGuestNetwork(t, probe, "")
	const slot = 15
	mac, err := attachProbeNIC(ctx, socket, vm.ID, slot)
	if err != nil {
		t.Fatal(err)
	}
	after := waitHotplugGuestNetwork(t, probe, mac)
	if after != before {
		t.Fatalf("guest rebooted when adding the network adapter: %s != %s", before, after)
	}
	if state, err := State(ctx, socket); err != nil || !state.Running {
		t.Fatalf("QEMU did not keep running: %+v, %v", state, err)
	}
	t.Logf("The running Linux guest boot %s detected VirtIO NIC %s in slot %d", after, mac, slot)
}

func attachProbeNIC(ctx context.Context, socket, vmID string, slot uint8) (string, error) {
	mac := network.MAC(network.VMPortID(vmID, slot))
	err := withMonitor(ctx, socket, func(monitor *qmp) error {
		netdev := qemuAdapterNetdev(slot)
		if err := monitor.callWith("netdev_add", map[string]any{"type": "user", "id": netdev, "restrict": true}, nil); err != nil {
			return err
		}
		device := map[string]string{"driver": string(NICVirtIO), "id": qemuHotplugNIC(slot),
			"netdev": netdev, "mac": mac, "bus": "pcie.0"}
		if err := monitor.callWith("device_add", device, nil); err == nil {
			return fmt.Errorf("Q35 unexpectedly allowed hotplug on its root bus")
		}
		device["bus"], device["addr"] = qemuNetworkRootPort(slot), "0x0"
		return monitor.callWith("device_add", device, nil)
	})
	return mac, err
}

func waitGuestProbeSerial(t *testing.T, ctx context.Context, socket string) net.Conn {
	t.Helper()
	dialer := net.Dialer{}
	for ctx.Err() == nil {
		conn, err := dialer.DialContext(ctx, "unix", socket)
		if err == nil {
			return conn
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("QEMU serial socket %q never became available", socket)
	return nil
}

func waitHotplugGuestNetwork(t *testing.T, probe *bufio.Scanner, mac string) string {
	t.Helper()
	for probe.Scan() {
		fields := strings.Fields(probe.Text())
		if len(fields) >= 3 && fields[0] == "BBH_HOTPLUG_PROBE" && ValidID(fields[1]) &&
			((mac == "" && len(fields) == 3 && fields[2] == "00:00:00:00:00:00") || slices.Contains(fields[2:], mac)) {
			return fields[1]
		}
	}
	t.Fatalf("Linux guest did not report the expected network device %q: %v", mac, probe.Err())
	return ""
}
