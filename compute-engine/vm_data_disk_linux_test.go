//go:build linux

package compute

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeVMDataDiskHotplug(t *testing.T) {
	kernel, initrd := os.Getenv("BBHYPER_TEST_DATA_DISK_KERNEL"), os.Getenv("BBHYPER_TEST_DATA_DISK_INITRD")
	if kernel == "" || initrd == "" {
		t.Skip("requires a Linux kernel and a guest initramfs with virtio-scsi")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	defer cancel()
	disk := VMDataDisk{ID: NewID(), Slot: 1, SizeGiB: 1}
	second := VMDataDisk{ID: NewID(), Slot: 2, SizeGiB: 2}
	vm := Definition{Version: Version, ID: NewID(), Name: "Data disk probe", VCPUs: 1, MemoryMiB: 384, DiskGiB: 1, DataDiskController: true}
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
		var err error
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
	if _, _, err := prepareVMDataDiskLaunch(nil, state, saved, 0); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a missing data disk must stop VM startup: %v", err)
	}
	if err := provisionDisk(ctx, path, disk.SizeGiB); err != nil {
		t.Fatal(err)
	}
	if _, _, err := prepareVMDataDiskLaunch(nil, state, saved, 0); !errors.Is(err, ErrVMDataDiskConflict) {
		t.Fatalf("a replacement disk with the same filename must be refused: %v", err)
	}
	t.Log("BBHYPER_VM_LIVE_DATA_DISK_OK Linux wrote to two added disks without restarting and read their data after cold boot")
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
	args, files, err := prepareVMDataDiskLaunch(args, state, vm, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer closeVMDataDiskFiles(files)
	args = append(args, "-kernel", kernel, "-initrd", initrd, "-append", "rdinit=/init console=ttyS0 loglevel=4 panic=-1")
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
	for serial.Scan() {
		line := strings.Fields(serial.Text())
		if len(line) == 2 && line[0] == marker && ValidID(line[1]) {
			return line[1]
		}
	}
	t.Fatalf("Linux guest did not report %s: %v", marker, serial.Err())
	return ""
}
