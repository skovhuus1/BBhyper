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
	path := filepath.Join(t.TempDir(), "data.qcow2")
	if err := provisionDisk(ctx, path, disk.SizeGiB); err != nil {
		t.Fatal(err)
	}
	vm := Definition{Version: Version, ID: NewID(), Name: "Data disk probe", VCPUs: 1, MemoryMiB: 384, DiskGiB: 1}
	boot := runDataDiskProbe(t, ctx, vm, kernel, initrd, VMDataDisk{}, path, func(socket string, serial *bufio.Scanner) string {
		before := waitDataDiskProbe(t, serial, "BBH_DISK_WAITING")
		file, err := os.OpenFile(path, os.O_RDWR, 0)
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
			if err := applyLiveDataDisk(ctx, socket, disk, neverOpen); err != nil {
				t.Fatalf("attach or confirm the saved disk: %v", err)
			}
		}
		if after := waitDataDiskProbe(t, serial, "BBH_DISK_DATA_WRITTEN"); after != before {
			t.Fatalf("disk attachment rebooted the Linux guest: %s vs %s", before, after)
		}
		return before
	})
	runDataDiskProbe(t, ctx, vm, kernel, initrd, disk, path, func(socket string, serial *bufio.Scanner) string {
		if after := waitDataDiskProbe(t, serial, "BBH_DISK_DATA_PRESENT"); after == boot {
			t.Fatal("expected a fresh boot with the saved disk and its existing data")
		}
		state, err := observeLiveDataDisk(ctx, socket, disk)
		if err != nil || !state.attached {
			t.Fatalf("cold start changed the saved disk identity: %+v, %v", state, err)
		}
		return ""
	})
	t.Log("BBHYPER_VM_LIVE_DATA_DISK_OK Linux wrote to the new disk without restarting and read the data after cold boot")
}

func runDataDiskProbe(t *testing.T, ctx context.Context, vm Definition, kernel, initrd string, disk VMDataDisk, path string,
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
	args = addQEMUDataDiskController(args)
	var files []*os.File
	if disk != (VMDataDisk{}) {
		file, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		files = append(files, file)
		args, err = appendQEMUDataDisk(args, disk, 3)
		if err != nil {
			t.Fatal(err)
		}
	}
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
