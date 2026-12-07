package compute

import (
	"bufio"
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestNativeVMMemoryHotplug(t *testing.T) {
	kernel, initrd := os.Getenv("BBHYPER_TEST_CPU_HOTPLUG_KERNEL"), os.Getenv("BBHYPER_TEST_CPU_HOTPLUG_INITRD")
	if kernel == "" || initrd == "" {
		t.Skip("requires a Linux kernel and a guest initramfs that reports its total memory")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	defer cancel()
	vm := Definition{Version: Version, ID: NewID(), Name: "RAM hotplug probe",
		VCPUs: 1, MemoryMiB: 384, DiskGiB: 1, MemoryHotplug: MemoryHotplug{BaseMiB: 384, CapacityMiB: 640}}
	expanded := vm
	options := "memhp_default_state=online"
	var firstTotal uint64
	current := runHardwareHotplugProbe(t, ctx, vm, kernel, initrd, options, func(socket string, serial *bufio.Scanner) string {
		before, initial := waitHotplugGuestMemory(t, serial, 1)
		firstTotal = initial

		// Interrupt the operation after creating the first backend but before device_add.
		if err := withMonitor(ctx, socket, func(monitor *qmp) error {
			return monitor.callWith("object-add", map[string]any{
				"qom-type": "memory-backend-ram", "id": memoryBackendID(0), "size": uint64(128) << 20,
			}, nil)
		}); err != nil {
			t.Fatalf("stage interrupted RAM attachment: %v", err)
		}
		for slot := uint64(1); slot <= 2; slot++ {
			desired := vm.MemoryMiB + slot*128
			next, err := expanded.MemoryHotplug.Expand(expanded.MemoryMiB, desired)
			if err != nil {
				t.Fatalf("plan DIMM %d: %v", slot, err)
			}
			expanded.MemoryMiB, expanded.MemoryHotplug = desired, next
			for range 2 {
				if err := applyLiveMemoryHotplug(ctx, socket, expanded); err != nil {
					t.Fatalf("attach or confirm DIMM %d: %v", slot, err)
				}
			}
			if after, _ := waitHotplugGuestMemory(t, serial, initial+slot*112*1024); after != before {
				t.Fatalf("RAM attachment rebooted the guest: %s vs %s", before, after)
			}
			observed, err := readState(ctx, socket, runtimeObservation{memoryHotplug: next})
			if err != nil || observed.InstalledMemoryMiB != desired {
				t.Fatalf("inventory did not report the confirmed memory: %+v, %v", observed, err)
			}
		}
		if err := applyLiveMemoryHotplug(ctx, socket, vm); !errors.Is(err, ErrMemoryHotplugConflict) {
			t.Fatalf("expected a refusal to discard the installed DIMMs, got %v", err)
		}
		return before
	})
	runHardwareHotplugProbe(t, ctx, expanded, kernel, initrd, options, func(_ string, serial *bufio.Scanner) string {
		if boot, _ := waitHotplugGuestMemory(t, serial, firstTotal+224*1024); boot == current {
			t.Fatal("expected a fresh boot with both DIMMs")
		}
		return ""
	})
	t.Log("BBHYPER_VM_LIVE_MEMORY_OK Linux onlined two added DIMMs without restarting and booted with both")
}

func waitHotplugGuestMemory(t *testing.T, serial *bufio.Scanner, minimumKiB uint64) (string, uint64) {
	t.Helper()
	for serial.Scan() {
		line := strings.Fields(serial.Text())
		if len(line) != 3 || line[0] != "BBHYPER_MEMORY" || !ValidID(line[1]) {
			continue
		}
		if total, err := strconv.ParseUint(line[2], 10, 64); err == nil && total >= minimumKiB {
			return line[1], total
		}
	}
	t.Fatalf("Linux guest did not report at least %d KiB of RAM: %v", minimumKiB, serial.Err())
	return "", 0
}
