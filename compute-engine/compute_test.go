package compute

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDefinitionPublishesOnce(t *testing.T) {
	dir := t.TempDir()
	machine := Definition{Version: Version, ID: NewID(), Name: "Test", VCPUs: 1, MemoryMiB: 512, DiskGiB: 1}
	if err := Save(dir, machine); err != nil {
		t.Fatal(err)
	}
	modified := machine
	modified.Name = "Must not replace first definition"
	if err := Save(dir, modified); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected an existing-file error, got %v", err)
	}
	loaded, err := Load(dir, machine.ID)
	if err != nil || loaded != machine {
		t.Fatalf("unexpected definition %v: %v", loaded, err)
	}
	invalid := machine
	invalid.ISO = "../existing-data.iso"
	if err := invalid.Validate(); err == nil {
		t.Fatal("expected a managed ISO filename")
	}
}

func TestNativeQEMU(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_QEMU") != "1" {
		t.Skip("run with BBHYPER_TEST_QEMU=1 on a Linux host with QEMU installed")
	}
	t.Run("TCG", func(t *testing.T) { testQEMULifecycle(t, "tcg") })
	t.Run("KVM", func(t *testing.T) {
		device, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
		if err != nil {
			t.Skipf("the runner lacks access to /dev/kvm: %v", err)
		}
		device.Close()
		testQEMULifecycle(t, "kvm")
	})
}

func testQEMULifecycle(t *testing.T, acceleration string) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "qmp.sock")
	machine := Definition{Version: Version, ID: NewID(), Name: "QMP smoke", VCPUs: 1, MemoryMiB: 192, DiskGiB: 1}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	stopped := make(chan error, 1)
	go func() { stopped <- launch(ctx, machine, dir, dir, dir, acceleration) }()
	defer func() {
		cancel()
		<-stopped
	}()
	await := func(want string) {
		t.Helper()
		for ctx.Err() == nil {
			report, err := State(ctx, socket)
			if err == nil && report.State == want {
				return
			}
			select {
			case err := <-stopped:
				stopped <- err
				t.Fatalf("QEMU exited while waiting for %s: %v", want, err)
			default:
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("QMP did not report %s before the deadline", want)
	}
	await("running")
	if err := Apply(ctx, socket, "pause"); err != nil {
		t.Fatal(err)
	}
	await("paused")
	if err := Apply(ctx, socket, "resume"); err != nil {
		t.Fatal(err)
	}
	await("running")
	if err := Apply(ctx, socket, "shutdown"); err != nil {
		t.Fatal(err)
	}
	if disk, err := os.Stat(filepath.Join(dir, "disk.qcow2")); err != nil || disk.Size() < 4 {
		t.Fatalf("managed disk was not provisioned: %v", err)
	}
}
