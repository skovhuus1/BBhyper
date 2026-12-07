package compute

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"virtualization-platform/backup-engine"
	"virtualization-platform/network-engine"
)

func TestNativeBackupRestoreMappedAdapters(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_RESTORE_MAPPED_ADAPTERS") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable Linux host with the native disk tools")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	work, definitions, state, groups := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	raw := filepath.Join(work, "source.raw")
	buildGuestBoot(t, raw)
	if err := os.Truncate(raw, 12<<20); err != nil {
		t.Fatal(err)
	}
	source, err := NewVMAdditionalNetworkAdapters([]VMNetworkAdapter{
		{VMPort: network.VMPort{Slot: 1, VLAN: 105, Generation: strings.Repeat("a", 64), EgressKBps: 1250}, Model: NICE1000},
		{VMPort: network.VMPort{Slot: 3, VLAN: 110, Generation: strings.Repeat("b", 64)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	point := recoveryTestPointWithDefinition(t, work, raw, func(vm *Definition) {
		vm.SetAdditionalNetworkAdapters(source)
		vm.NetworkHotplug = true
	})
	vlan1, err := network.Group(groups, 1)
	if err != nil {
		t.Fatal(err)
	}
	destination := network.PortGroup{VLAN: 220, Name: "Destination", Generation: network.GroupRevision("restore-destination")}
	if err := network.PublishGroupRecord(groups, network.GroupRecord{PortGroup: destination, Revision: destination.Generation}, false); err != nil {
		t.Fatal(err)
	}
	mapping := func(generation string, vlan uint16) network.VMNetworkMappings {
		t.Helper()
		result, err := network.NewVMNetworkMappings([]network.VMNetworkMapping{
			{Slot: 1, VLAN: vlan1.VLAN, Generation: vlan1.Generation},
			{Slot: 3, VLAN: vlan, Generation: generation},
		})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	rejected := NewID()
	if _, err := restoreLocalVMBackup(ctx, point, BackupRestoreOptions{VMID: rejected, AdditionalNetworks: mapping(strings.Repeat("c", 64), 220)},
		definitions, state, groups); !errors.Is(err, network.ErrGroupChanged) {
		t.Fatalf("restore accepted a replacement destination group: %v", err)
	}
	if _, err := Load(definitions, rejected); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid restore exposed a VM: %v", err)
	}
	id := NewID()
	vm, err := restoreLocalVMBackup(ctx, point, BackupRestoreOptions{VMID: id, AdditionalNetworks: mapping(destination.Generation, 220)},
		definitions, state, groups)
	if err != nil {
		t.Fatal(err)
	}
	adapters := vm.NetworkAdapters()
	if !vm.NetworkHotplug || len(adapters) != 2 || adapters[0].VLAN != 1 || adapters[0].EgressKBps != 1250 || adapters[0].Model != NICE1000 ||
		adapters[1].VLAN != 220 || adapters[1].Slot != 3 || network.MAC(network.VMPortID(id, 1)) == network.MAC(network.VMPortID(point.Manifest.VMID, 1)) {
		t.Fatalf("the restored VM lost adapter settings or reused the source MAC: %+v", adapters)
	}
	path := filepath.Join(state, "private", "bbhyper-guest-"+id, backup.DiskName)
	if output, err := exec.CommandContext(ctx, imageTool, "compare", "-f", "raw", "-F", "qcow2", raw, path).CombinedOutput(); err != nil {
		t.Fatalf("compare mapped VM disk with backup source: %s (%v)", output, err)
	}
	disconnected, err := restoreLocalVMBackup(ctx, point, BackupRestoreOptions{VMID: NewID()},
		definitions, state, groups)
	if err != nil || !disconnected.NetworkHotplug || len(disconnected.NetworkAdapters()) != 2 || disconnected.HasConnectedNetworkAdapters() {
		t.Fatalf("disconnected restore removed the adapter or attached it to a network: %+v, %v", disconnected, err)
	}
	guestState := filepath.Join(state, "private", "bbhyper-guest-"+disconnected.ID)
	socket, stop := startBackupTestVM(t, ctx, disconnected, guestState, work)
	defer stop()
	awaitGuestSerial(t, ctx, serialSocketForMonitor(socket))
	var devices string
	if err := withMonitor(ctx, socket, func(monitor *qmp) error {
		return monitor.callWith("human-monitor-command", map[string]string{"command-line": "info network"}, &devices)
	}); err != nil {
		t.Fatal(err)
	}
	for _, adapter := range disconnected.NetworkAdapters() {
		mac := network.MAC(network.VMPortID(disconnected.ID, adapter.Slot))
		if !strings.Contains(devices, mac) {
			t.Fatalf("QEMU omitted disconnected VIF #%d: %s", adapter.Slot, devices)
		}
	}
	t.Log("BBHYPER_RESTORED_VM_ADAPTERS_OK")
}
