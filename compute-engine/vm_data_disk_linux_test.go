//go:build linux

package compute

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestObserveVMDataDiskStorageAllocation(t *testing.T) {
	dir := t.TempDir()
	vm := NewID()
	disk := VMDataDisk{ID: NewID(), Slot: 1, SizeGiB: 16}
	layout := ManagedVMState{Directory: true, directoryPath: dir}
	path := filepath.Join(dir, disk.fileName())
	var header [104]byte
	copy(header[:4], "QFI\xfb")
	binary.BigEndian.PutUint32(header[4:8], 3)
	binary.BigEndian.PutUint32(header[20:24], 16)
	binary.BigEndian.PutUint64(header[24:32], disk.SizeGiB<<30)
	if err := os.WriteFile(path, header[:], 0600); err != nil {
		t.Fatal(err)
	}
	if err := unix.Setxattr(path, dataDiskIdentityAttribute, []byte(disk.ID), 0); err != nil {
		t.Fatal(err)
	}
	observed := ObserveVMDataDiskStorage(t.Context(), vm, layout, disk)
	allocated := observed.AllocatedBytes
	if allocated == nil || *allocated <= 0 || uint64(*allocated) >= disk.SizeGiB<<30 {
		t.Fatalf("allocation was not read from the sparse image: %v", allocated)
	}
	if observed.SnapshotDependencies == nil || observed.SnapshotDependencies.Snapshots != 0 {
		t.Fatal("snapshot count was not confirmed as empty")
	}
	binary.BigEndian.PutUint32(header[60:64], 1)
	binary.BigEndian.PutUint64(header[64:72], 1<<16)
	if err := os.WriteFile(path, header[:], 0600); err != nil {
		t.Fatal(err)
	}
	if incomplete := ObserveVMDataDiskStorage(t.Context(), vm, layout, disk); incomplete.SnapshotDependencies != nil {
		t.Fatal("an incomplete snapshot table was reported as verified")
	}
	if err := unix.Setxattr(path, dataDiskIdentityAttribute, []byte(NewID()), 0); err != nil {
		t.Fatal(err)
	}
	if changed := ObserveVMDataDiskStorage(t.Context(), vm, layout, disk); changed != (VMDiskObservation{}) {
		t.Fatal("an image with a different disk identity was attributed to this VM disk")
	}
}

func TestNativeVMDataDiskSystemdOwner(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_VM_DATA_DISK_SYSTEMD") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable Linux node with systemd and QEMU")
	}
	stateRoot := "/var/lib"
	vm := Definition{ID: NewID(), Version: Version, Name: "Disposable private disk probe",
		VCPUs: 1, MemoryMiB: 384, DiskGiB: 1, DataDiskController: true}
	stateName := "bbhyper-guest-" + vm.ID
	state := filepath.Join(stateRoot, "private", stateName)
	t.Cleanup(func() {
		if err := os.Remove(filepath.Join(stateRoot, stateName)); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Error(err)
		}
		if err := os.RemoveAll(state); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	runGuestService := func(command ...string) {
		t.Helper()
		args := []string{"--wait", "--pipe", "--collect", "--property=DynamicUser=yes",
			"--property=StateDirectory=" + stateName, "--property=StateDirectoryMode=0700"}
		if output, err := exec.CommandContext(ctx, "/usr/bin/systemd-run", append(args, command...)...).CombinedOutput(); err != nil {
			t.Fatalf("guest state service: %v: %s", err, output)
		}
	}
	definitions := t.TempDir()
	if err := Save(definitions, vm); err != nil {
		t.Fatal(err)
	}
	first := VMDataDisk{ID: NewID(), Slot: 1, SizeGiB: 1}
	if _, err := attachLocalVMDataDisk(ctx, definitions, stateRoot, "", vm, first, "stopped"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(stateRoot, stateName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the agent created state outside the private directory: %v", err)
	}
	runGuestService("/bin/sh", "-ec", `test -w "$STATE_DIRECTORY/$1"`, "disk-probe", first.fileName())
	second := VMDataDisk{ID: NewID(), Slot: 2, SizeGiB: 1}
	if err := provisionVMDataDisk(ctx, state, second); err != nil {
		t.Fatal(err)
	}
	runGuestService("/bin/sh", "-ec", `test -w "$STATE_DIRECTORY/$1" && test -w "$STATE_DIRECTORY/$2"`,
		"disk-probe", first.fileName(), second.fileName())
	t.Log("BBHYPER_VM_DATA_DISK_DYNAMIC_USER_OK A stopped VM received private state and a new guest service reopened both disks")
}

func TestNativeVMDataDiskHotplug(t *testing.T) {
	kernel, initrd := os.Getenv("BBHYPER_TEST_DATA_DISK_KERNEL"), os.Getenv("BBHYPER_TEST_DATA_DISK_INITRD")
	if kernel == "" || initrd == "" {
		t.Skip("requires a Linux kernel and a guest initramfs with virtio-scsi")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	defer cancel()
	disk := VMDataDisk{ID: NewID(), Slot: 1, SizeGiB: 1}
	second := VMDataDisk{ID: NewID(), Slot: 2, SizeGiB: 2}
	vm := Definition{Version: Version, ID: NewID(), Name: "Hotplug probe", VCPUs: 1, CPUHotplugCapacity: 3,
		MemoryMiB: 384, MemoryHotplug: MemoryHotplug{BaseMiB: 384, CapacityMiB: 640}, DiskGiB: 1,
		NetworkHotplug: true, DataDiskController: true}
	stateRoot := t.TempDir()
	state := filepath.Join(stateRoot, "bbhyper-guest-"+vm.ID)
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(state, disk.fileName())
	definitions := t.TempDir()
	if err := Save(definitions, vm); err != nil {
		t.Fatal(err)
	}
	boot := runDataDiskProbe(t, ctx, vm, kernel, initrd, state, func(socket string, serial *bufio.Scanner) string {
		before := waitDataDiskProbe(t, serial, "BBH_DISK_WAITING")
		if initialCPU := waitHotplugGuestCPU(t, serial, "0"); initialCPU != before {
			t.Fatalf("CPU baseline reported a different boot: %s vs %s", initialCPU, before)
		}
		_, initialMemory := waitHotplugGuestMemory(t, serial, 1)
		if initialNIC := waitHotplugGuestNetwork(t, serial, ""); initialNIC != before {
			t.Fatalf("network baseline reported a different boot: %s vs %s", initialNIC, before)
		}
		expanded := vm
		expanded.VCPUs = 3
		if err := applyLiveCPUHotplug(ctx, socket, expanded); err != nil {
			t.Fatal(err)
		}
		if after := waitHotplugGuestCPU(t, serial, "0-2"); after != before {
			t.Fatalf("CPU attachment rebooted the guest: %s vs %s", before, after)
		}
		memory, err := vm.MemoryHotplug.Expand(vm.MemoryMiB, 512)
		if err != nil {
			t.Fatal(err)
		}
		expanded.MemoryMiB, expanded.MemoryHotplug = 512, memory
		if err := applyLiveMemoryHotplug(ctx, socket, expanded); err != nil {
			t.Fatal(err)
		}
		if after, _ := waitHotplugGuestMemory(t, serial, initialMemory+112*1024); after != before {
			t.Fatalf("RAM attachment rebooted the guest: %s vs %s", before, after)
		}
		mac, err := attachProbeNIC(ctx, socket, vm.ID, 15)
		if err != nil {
			t.Fatal(err)
		}
		if after := waitHotplugGuestNetwork(t, serial, mac); after != before {
			t.Fatalf("NIC attachment rebooted the guest: %s vs %s", before, after)
		}
		if err := CommitEdit(definitions, expanded); err != nil {
			t.Fatal(err)
		}
		vm = expanded
		vm, err = recordLocalVMDataDisk(ctx, definitions, state, vm, disk)
		if err != nil {
			t.Fatalf("record the intended disk before staging QEMU: %v", err)
		}
		file, err := openVMDataDisk(state, disk)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()

		// Interrupt staging after blockdev-add, with no guest device yet.
		if err := withMonitor(ctx, socket, func(m *qmp) error {
			if err := m.addFileToFDSet(file, disk.fdSet(), disk.opaque()); err != nil {
				return err
			}
			block, err := disk.blockOptions()
			if err != nil {
				return err
			}
			return m.callWith("blockdev-add", json.RawMessage(block), nil)
		}); err != nil {
			t.Fatalf("stage interrupted attachment: %v", err)
		}
		neverOpen := func() (*os.File, error) {
			return nil, errors.New("QEMU already holds the original disk")
		}
		conflicting := disk
		conflicting.ID = NewID()
		if err := applyLiveDataDisk(ctx, socket, conflicting, neverOpen); !errors.Is(err, ErrVMDataDiskConflict) {
			t.Fatalf("expected the staged disk to block an unrelated attachment: %v", err)
		}
		for range 2 {
			if _, err := attachLocalVMDataDisk(ctx, definitions, stateRoot, socket, vm, disk, "running"); err != nil {
				t.Fatalf("attach or confirm the saved disk: %v", err)
			}
		}
		if after := waitDataDiskProbe(t, serial, "BBH_DISK_DATA_WRITTEN"); after != before {
			t.Fatalf("disk attachment rebooted the Linux guest: %s vs %s", before, after)
		}
		vm, err = attachLocalVMDataDisk(ctx, definitions, stateRoot, socket, vm, second, "running")
		if err != nil {
			t.Fatalf("attach an additional disk to a different target: %v", err)
		}
		if after := waitDataDiskProbe(t, serial, "BBH_DISK_SECOND_WRITTEN"); after != before {
			t.Fatalf("second disk attachment rebooted the Linux guest: %s vs %s", before, after)
		}
		observed, err := readState(ctx, socket, runtimeObservation{vcpus: true, memoryHotplug: memory, dataDisks: vm.DataDisks})
		if err != nil || observed.ActualVCPUs != 3 || observed.InstalledMemoryMiB != 512 ||
			!observed.AttachedDataDisks[0] || !observed.AttachedDataDisks[1] {
			t.Fatalf("runtime inventory missed attached resources: %+v, %v", observed, err)
		}
		if err := growRunningDataDisk(ctx, socket, file, disk, 2<<30, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		if after := waitDataDiskProbe(t, serial, "BBH_DISK_GROWTH_WRITTEN"); after != before {
			t.Fatalf("disk expansion rebooted the Linux guest: %s vs %s", before, after)
		}
		disk.SizeGiB = 2
		vm.DataDisks[0] = disk
		if err := CommitEdit(definitions, vm); err != nil {
			t.Fatal(err)
		}
		return before
	})
	saved, err := Load(definitions, vm.ID)
	if err != nil || saved != vm {
		t.Fatalf("read the persisted disk layout: %+v, %v", saved, err)
	}
	runDataDiskProbe(t, ctx, saved, kernel, initrd, state, func(socket string, serial *bufio.Scanner) string {
		if after := waitDataDiskProbe(t, serial, "BBH_DISK_DATA_PRESENT"); after == boot {
			t.Fatal("expected a fresh boot with the saved disk and its existing data")
		}
		if after := waitDataDiskProbe(t, serial, "BBH_DISK_SECOND_PRESENT"); after == boot {
			t.Fatal("expected a fresh boot with data from the second disk")
		}
		if after := waitDataDiskProbe(t, serial, "BBH_DISK_GROWTH_PRESENT"); after == boot {
			t.Fatal("expected a fresh boot with data from the expanded area")
		}
		for _, expected := range []VMDataDisk{disk, second} {
			observed, err := observeLiveDataDisk(ctx, socket, expected)
			if err != nil || !observed.attached {
				t.Fatalf("cold start changed saved disk %d: %+v, %v", expected.Slot, observed, err)
			}
		}
		return ""
	})
	if err := os.Rename(path, path+".moved"); err != nil {
		t.Fatal(err)
	}
	if _, err := attachLocalVMDataDisk(ctx, definitions, stateRoot, "", saved, disk, "stopped"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("replay recreated a missing disk: %v", err)
	}
	if _, _, err := prepareVMDataDiskLaunch(nil, state, saved, 0, nil); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a missing data disk must stop VM startup: %v", err)
	}
	if err := provisionDisk(ctx, path, disk.SizeGiB); err != nil {
		t.Fatal(err)
	}
	if _, _, err := prepareVMDataDiskLaunch(nil, state, saved, 0, nil); !errors.Is(err, ErrVMDataDiskConflict) {
		t.Fatalf("a replacement disk with the same filename must be refused: %v", err)
	}
	t.Log("BBHYPER_VM_LIVE_DATA_DISK_OK Linux detected new hardware in one boot and read back data written to the expanded region after cold boot")
}

func runDataDiskProbe(t *testing.T, ctx context.Context, vm Definition, kernel, initrd, state string,
	check func(string, *bufio.Scanner) string,
) string {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	work := t.TempDir()
	system, socket := filepath.Join(work, "system.qcow2"), filepath.Join(work, "qmp.sock")
	if err := provisionDisk(ctx, system, vm.DiskGiB); err != nil {
		t.Fatal(err)
	}
	args, err := qemuArguments(vm, system, socket, "", "kvm")
	if err != nil {
		t.Fatal(err)
	}
	args, files, err := prepareVMDataDiskLaunch(args, state, vm, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closeVMDataDiskFiles(files)
	args = append(args, "-kernel", kernel, "-initrd", initrd, "-append",
		"rdinit=/init console=ttyS0 loglevel=4 panic=-1 memhp_default_state=online bbh_data_growth=1")
	process, err := startQEMU(ctx, args, files...)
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

func waitDataDiskProbe(t *testing.T, serial *bufio.Scanner, marker string) string {
	t.Helper()
	var recent [8]string
	count := 0
	for serial.Scan() {
		raw := serial.Text()
		recent[count%len(recent)] = raw
		count++
		line := strings.Fields(raw)
		if len(line) == 2 && line[0] == marker && ValidID(line[1]) {
			return line[1]
		}
	}
	t.Fatalf("Linux guest did not report %s: %v (last output: %q)", marker, serial.Err(), recent)
	return ""
}
