package compute

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/network-engine"
)

func TestNativeVMExport(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_VM_EXPORT") != "1" {
		t.Skip("requires a disposable Debian host with systemd, QEMU, binutils and bubblewrap")
	}
	definitions, storage, media, groups := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	raw := filepath.Join(media, "source.raw")
	buildGuestBoot(t, raw)
	const capacity = 12 << 20
	disk, err := os.OpenFile(raw, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := disk.Truncate(capacity); err != nil {
		disk.Close()
		t.Fatal(err)
	}
	if _, err := disk.WriteAt([]byte("BBHyper export data probe"), capacity-512); err != nil {
		disk.Close()
		t.Fatal(err)
	}
	if err := disk.Close(); err != nil {
		t.Fatal(err)
	}
	port := network.PortGroup{VLAN: 38, Name: "Drift & <Lab>"}
	if err := network.Define(groups, port); err != nil {
		t.Fatal(err)
	}
	vm := Definition{Version: Version, ID: NewID(), Name: "Server & <Lab>", VCPUs: 2,
		MemoryMiB: 384, DiskBus: DiskBusVirtIO, NetworkVLAN: port.VLAN, ModernCPU: VMModernCPUAvailable()}
	vm, err = importLocalVM(t.Context(), vm, raw, "raw", definitions, storage, groups)
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(storage, "private", "bbhyper-guest-"+vm.ID)
	source := filepath.Join(state, "disk.qcow2")
	original, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	// A guest launched with systemd DynamicUser owns its previously imported disk.
	const guestUID = 64612
	const guestGID = 64612
	for _, path := range []string{state, source, filepath.Join(state, importReceipt)} {
		if err := os.Chown(path, guestUID, guestGID); err != nil {
			t.Fatal(err)
		}
	}
	archive := filepath.Join(media, "export.ova")
	bundle, err := exportLocalVM(t.Context(), vm.ID, archive, definitions, storage, groups)
	if err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(source)
	if err != nil || !bytes.Equal(original, after) {
		t.Fatalf("the export changed the source image: %v", err)
	}
	var diskOwner unix.Stat_t
	if err := unix.Stat(source, &diskOwner); err != nil || diskOwner.Uid != guestUID || diskOwner.Gid != guestGID || diskOwner.Mode&0777 != 0600 {
		t.Fatalf("the export changed source disk permissions: %+v, %v", diskOwner, err)
	}
	current, err := Load(definitions, vm.ID)
	if err != nil || current != vm {
		t.Fatalf("the export changed the VM definition: %v", err)
	}
	data, err := os.ReadFile(archive)
	if err != nil || bundle.VMID != vm.ID || bundle.VirtualBytes != capacity ||
		bundle.Bytes != int64(len(data)) || bundle.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
		t.Fatalf("incorrect export receipt: %+v, %v", bundle, err)
	}
	fi, err := os.Stat(archive)
	if err != nil || fi.Mode().Perm() != 0600 {
		t.Fatalf("export is not private: %v, %v", fi, err)
	}
	if _, err := exportLocalVM(t.Context(), vm.ID, archive, definitions, storage, groups); !errors.Is(err, os.ErrExist) {
		t.Fatalf("repeated export did not protect the archive: %v", err)
	}

	preview, err := previewOVFExport(t.Context(), diskImportOrigin{Path: archive, Format: "ova"})
	if err != nil {
		t.Fatal(err)
	}
	metadata := preview.Suggested
	if metadata.Name != vm.Name || metadata.VCPUs != vm.VCPUs || metadata.MemoryMiB != vm.MemoryMiB ||
		metadata.DiskBus != vm.DiskBus || metadata.ModernCPU != vm.ModernCPU ||
		metadata.SourceNetwork != port.Name || !metadata.Manifest {
		t.Fatalf("unexpected exported hardware: %+v", metadata)
	}
	restored, err := importLocalVM(t.Context(), Definition{
		Version: Version, ID: NewID(), Name: metadata.Name, VCPUs: metadata.VCPUs, MemoryMiB: metadata.MemoryMiB,
		DiskBus: metadata.DiskBus, ModernCPU: metadata.ModernCPU, GuestFirmware: metadata.GuestFirmware,
	}, archive, "ova", definitions, storage, groups)
	if err != nil {
		t.Fatal(err)
	}
	if restored.ModernCPU != vm.ModernCPU {
		t.Fatalf("restored CPU profile differs: %+v", restored)
	}
	destination := filepath.Join(storage, "private", "bbhyper-guest-"+restored.ID)
	if output, err := exec.CommandContext(t.Context(), imageTool, "compare", "-f", "raw", "-F", "qcow2",
		raw, filepath.Join(destination, "disk.qcow2")).CombinedOutput(); err != nil {
		t.Fatalf("the restored disk differs from the original: %v: %s", err, output)
	}
	t.Run("preserve and map additional adapters", func(t *testing.T) {
		originalGroup, err := network.Group(groups, port.VLAN)
		if err != nil {
			t.Fatal(err)
		}
		targetGroup := network.PortGroup{VLAN: 52, Name: "Import lab", Generation: network.GroupRevision("ova-adapter-target")}
		if err := network.PublishGroupRecord(groups, network.GroupRecord{PortGroup: targetGroup, Revision: targetGroup.Generation}, false); err != nil {
			t.Fatal(err)
		}
		extra, err := NewVMAdditionalNetworkAdapters([]VMNetworkAdapter{
			{VMPort: network.VMPort{Slot: 2, VLAN: originalGroup.VLAN, Generation: originalGroup.Generation}, Model: NICE1000},
			{VMPort: network.VMPort{Slot: 7}, Model: NICRTL8139},
		})
		if err != nil {
			t.Fatal(err)
		}
		sourceVM := vm
		sourceVM.NICModel = NICE1000E
		sourceVM.SetAdditionalNetworkAdapters(extra)
		if err := CommitEdit(definitions, sourceVM); err != nil {
			t.Fatal(err)
		}
		archive := filepath.Join(media, "multi.ova")
		if _, err := exportLocalVM(t.Context(), sourceVM.ID, archive, definitions, storage, groups); err != nil {
			t.Fatal(err)
		}
		origin := diskImportOrigin{Path: archive, Format: "ova"}
		preview, err := previewOVFExport(t.Context(), origin)
		if err != nil {
			t.Fatal(err)
		}
		hardware := preview.Suggested.AdditionalNetworkAdapters.Items()
		if preview.Suggested.PrimaryNICModel != NICE1000E || len(hardware) != 2 ||
			hardware[0] != (OVFNetworkAdapter{Slot: 2, SourceNetwork: port.Name + " · VLAN 38", Model: NICE1000}) ||
			hardware[1] != (OVFNetworkAdapter{Slot: 7, Model: NICRTL8139}) {
			t.Fatalf("the preview did not preserve the exported network hardware: %+v", preview.Suggested)
		}
		mappings, err := network.NewVMNetworkMappings([]network.VMNetworkMapping{
			{Slot: 2, VLAN: targetGroup.VLAN, Generation: targetGroup.Generation}, {Slot: 7},
		})
		if err != nil {
			t.Fatal(err)
		}
		pick := VMImportSpec{Name: "Mapped OVA", VCPUs: 2, MemoryMiB: 384, DiskBus: DiskBusVirtIO,
			Source: preview, AdditionalNetworks: mappings}
		id := NewID()
		if !pick.Valid(id) {
			t.Fatalf("the preview could not form an import request: %+v", pick)
		}
		origin.Revision, origin.VirtualBytes = preview.Revision, preview.VirtualBytes
		origin.OVFModel = preview.Suggested.PrimaryNICModel
		if _, err := importVMFromDisk(t.Context(), pick.Definition(id), origin, definitions, storage, groups); !errors.Is(err, ErrImportChanged) {
			t.Fatalf("an import without the verified adapter metadata was accepted: %v", err)
		}
		origin.OVFAdapters = preview.Suggested.AdditionalNetworkAdapters
		newVM, err := importVMFromDisk(t.Context(), pick.Definition(id), origin, definitions, storage, groups)
		if err != nil {
			t.Fatal(err)
		}
		mapped := newVM.NetworkAdapters()
		if len(mapped) != 2 || mapped[0].VLAN != targetGroup.VLAN || mapped[1].Connected() || mapped[1].Slot != 7 {
			t.Fatalf("the imported VM did not use the selected port groups: %+v", mapped)
		}
		disk := filepath.Join(storage, "private", "bbhyper-guest-"+newVM.ID, "disk.qcow2")
		if output, err := exec.CommandContext(t.Context(), imageTool, "compare", "-f", "raw", "-F", "qcow2", raw, disk).CombinedOutput(); err != nil {
			t.Fatalf("the mapped VM disk differs from its export: %v: %s", err, output)
		}
		t.Log("BBHYPER_OVA_NETWORK_ADAPTERS_OK")
	})

	ctx, stop := context.WithTimeout(t.Context(), 45*time.Second)
	socket := SocketPath(restored.ID)
	run := filepath.Dir(socket)
	if err := os.Mkdir(run, 0700); err != nil {
		stop()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(run) })
	done := make(chan error, 1)
	go func() { done <- launch(ctx, restored, destination, run, media, "tcg") }()
	defer func() { stop(); <-done }()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if status, err := State(ctx, socket); err == nil && status.Running {
			break
		}
		select {
		case err := <-done:
			done <- err
			t.Fatalf("restored guest exited: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
	awaitGuestSerial(t, ctx, serialSocketForMonitor(socket))
	runningArchive := filepath.Join(media, "running.ova")
	if _, err := exportLocalVM(ctx, restored.ID, runningArchive, definitions, storage, groups); !errors.Is(err, ErrPowerState) {
		t.Fatalf("export accepted a running VM: %v", err)
	}
	if _, err := os.Stat(runningArchive); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a rejected export created an archive: %v", err)
	}
	t.Log("BBHyper restored the OVA, matched the full disk with QEMU and received the guest boot marker over serial.")
}
