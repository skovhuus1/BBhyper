package compute

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type guestMemorySample struct {
	boot string
	kiB  uint64
}

func TestNativeMemoryBalloon(t *testing.T) {
	image := os.Getenv("BBHYPER_TEST_MEMORY_BALLOON_ISO")
	if image == "" {
		t.Skip("requires the Linux balloon probe ISO")
	}
	vm := Definition{Version: Version, ID: NewID(), Name: "Dynamic memory probe", VCPUs: 1, MemoryMiB: 384,
		DiskGiB: 1, ISO: filepath.Base(image), MemoryBalloon: MemoryBalloon{MinimumMiB: 256}}
	initialKiB := uint64(0)
	initialBoot := ""
	t.Run("lower-and-raise", func(t *testing.T) {
		ctx, socket, samples := runMemoryProbe(t, vm, image)
		initial := waitMemorySample(t, ctx, samples, func(guestMemorySample) bool { return true })
		initialKiB, initialBoot = initial.kiB, initial.boot
		if got, err := ReadVMMemory(ctx, socket); err != nil || got != vm.MemoryMiB<<20 {
			t.Fatalf("initial QMP allocation: %d bytes, %v", got, err)
		}
		belowMinimum := vm
		belowMinimum.MemoryBalloon.TargetMiB = 255
		if err := applyMemoryTarget(ctx, socket, belowMinimum); !errors.Is(err, ErrMemoryBalloonUnavailable) {
			t.Fatalf("accepted a target below the minimum: %v", err)
		}
		smaller := vm
		smaller.MemoryBalloon.TargetMiB = 256
		if err := applyMemoryTarget(ctx, socket, smaller); err != nil {
			t.Fatal(err)
		}
		lower := waitMemorySample(t, ctx, samples, func(s guestMemorySample) bool { return s.kiB+96*1024 <= initial.kiB })
		if lower.boot != initial.boot {
			t.Fatal("VM restarted while reducing its memory")
		}
		if err := applyMemoryTarget(ctx, socket, vm); err != nil {
			t.Fatal(err)
		}
		raised := waitMemorySample(t, ctx, samples, func(s guestMemorySample) bool { return s.kiB+16*1024 >= initial.kiB })
		if raised.boot != initial.boot {
			t.Fatal("VM restarted while increasing its memory")
		}
		t.Logf("Same guest boot: MemTotal %d → %d → %d KiB. QMP confirmed 384 → 256 → 384 MiB.", initial.kiB, lower.kiB, raised.kiB)
	})
	if initialKiB == 0 {
		t.Fatal("initial guest memory was unavailable")
	}
	t.Run("saved-target-at-start", func(t *testing.T) {
		vm.MemoryBalloon.TargetMiB = 288
		dir := t.TempDir()
		if err := Save(dir, vm); err != nil {
			t.Fatal(err)
		}
		saved, err := Load(dir, vm.ID)
		if err != nil {
			t.Fatal(err)
		}
		ctx, socket, samples := runMemoryProbe(t, saved, image)
		started := waitMemorySample(t, ctx, samples, func(s guestMemorySample) bool { return s.kiB+64*1024 <= initialKiB })
		if started.boot == initialBoot {
			t.Fatal("the boot proof reused the old VM process")
		}
		if got, err := ReadVMMemory(ctx, socket); err != nil || got != 288<<20 {
			t.Fatalf("expected the saved target after boot: %d bytes, %v", got, err)
		}
		t.Logf("A new guest boot applied the saved 288 MiB target. Guest MemTotal %d KiB.", started.kiB)
	})
}

func runMemoryProbe(t *testing.T, vm Definition, image string) (context.Context, string, <-chan guestMemorySample) {
	t.Helper()
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	stopped := make(chan struct{})
	var qemuErr error
	go func() {
		qemuErr = launch(ctx, vm, dir, dir, filepath.Dir(image), "kvm")
		close(stopped)
	}()
	t.Cleanup(func() { cancel(); <-stopped })
	dialer := net.Dialer{}
	var serial net.Conn
	for serial == nil {
		serial, _ = dialer.DialContext(ctx, "unix", filepath.Join(dir, "serial.sock"))
		if serial != nil {
			break
		}
		select {
		case <-stopped:
			t.Fatalf("QEMU exited early: %v", qemuErr)
		case <-ctx.Done():
			t.Fatal("QEMU did not open its serial socket")
		case <-time.After(100 * time.Millisecond):
		}
	}
	t.Cleanup(func() { _ = serial.Close() })
	samples := make(chan guestMemorySample, 2)
	go func() {
		defer close(samples)
		scanner := bufio.NewScanner(serial)
		for scanner.Scan() {
			var sample guestMemorySample
			if _, err := fmt.Sscanf(scanner.Text(), "BBHYPER_MEMORY %s %d", &sample.boot, &sample.kiB); err != nil {
				continue
			}
			select {
			case samples <- sample:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ctx, filepath.Join(dir, "qmp.sock"), samples
}

func waitMemorySample(t *testing.T, ctx context.Context, samples <-chan guestMemorySample, matches func(guestMemorySample) bool) guestMemorySample {
	t.Helper()
	var last guestMemorySample
	for {
		select {
		case sample, ok := <-samples:
			if !ok {
				t.Fatalf("guest serial stream ended after %+v", last)
			}
			if matches(sample) {
				return sample
			}
			last = sample
		case <-ctx.Done():
			t.Fatalf("guest did not report the expected memory; last sample %+v", last)
		}
	}
}
