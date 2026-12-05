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

	"virtualization-platform/network-engine"
)

func TestNativeQEMUNICModels(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_NIC_MODELS") != "1" {
		t.Skip("requires a native QEMU runner")
	}
	models := AvailableVMNICModels(t.Context())
	if !slices.Equal(models, vmNICModels[:]) {
		t.Fatalf("QEMU reported NIC models %v, want %v", models, vmNICModels)
	}
	type pciID struct {
		Vendor uint16 `json:"vendor"`
		Device uint16 `json:"device"`
	}
	type device struct {
		ID     pciID `json:"id"`
		Bridge *struct {
			Devices []device `json:"devices"`
		} `json:"pci_bridge"`
	}
	type pciBus struct {
		Devices []device `json:"devices"`
	}
	var hasDevice func([]device, pciID) bool
	hasDevice = func(devices []device, identity pciID) bool {
		return slices.ContainsFunc(devices, func(item device) bool {
			return item.ID == identity || identity == (pciID{0x1af4, 0x1000}) && item.ID == (pciID{0x1af4, 0x1041}) ||
				item.Bridge != nil && hasDevice(item.Bridge.Devices, identity)
		})
	}

	for _, spec := range []struct {
		model VMNICModel
		id    pciID
	}{{"", pciID{0x1af4, 0x1000}}, {NICE1000, pciID{0x8086, 0x100e}}, {NICE1000E, pciID{0x8086, 0x10d3}}, {NICRTL8139, pciID{0x10ec, 0x8139}}} {
		t.Run(string(spec.model.Effective()), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			dir, err := os.MkdirTemp("", "bbh-nic-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(dir)
			disk, monitor := filepath.Join(dir, "disk.qcow2"), filepath.Join(dir, "qmp.sock")
			if output, err := exec.CommandContext(ctx, imageTool, "create", "-f", "qcow2", disk, "1G").CombinedOutput(); err != nil {
				t.Fatalf("create fixture disk: %v: %s", err, output)
			}
			vm := Definition{Version: Version, ID: NewID(), Name: "NIC fixture", VCPUs: 1, MemoryMiB: 128,
				DiskGiB: 1, NetworkVLAN: 203, NICModel: spec.model, BootOrder: "network,disk,cdrom"}
			args, err := qemuArguments(vm, disk, monitor, "", "tcg")
			if err != nil {
				t.Fatal(err)
			}
			nic := string(spec.model.Effective()) + ",netdev=guestnet,mac=" + network.MAC(vm.ID) + ",bootindex=1"
			if !slices.Contains(args, nic) {
				t.Fatalf("QEMU arguments lost the selected NIC, MAC or boot index: %v", args)
			}
			backend := slices.IndexFunc(args, func(arg string) bool { return strings.HasPrefix(arg, "tap,id=guestnet,") })
			if backend < 0 {
				t.Fatal("QEMU arguments lack a guest network backend")
			}
			args[backend] = "user,id=guestnet,restrict=on"
			process, err := startQEMU(ctx, append(args, "-S"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = process.Process.Kill(); _ = process.Wait() }()
			var busses []pciBus
			for attempt := 0; attempt < 30; attempt++ {
				err = withMonitor(ctx, monitor, func(q *qmp) error { return q.call("query-pci", &busses) })
				if err == nil {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
			if err != nil || !slices.ContainsFunc(busses, func(bus pciBus) bool { return hasDevice(bus.Devices, spec.id) }) {
				t.Fatalf("QEMU did not expose PCI network adapter %x:%x: %v", spec.id.Vendor, spec.id.Device, err)
			}
		})
	}
}
