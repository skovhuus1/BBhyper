package compute

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeGuestFirmwareRestart(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_GUEST_FIRMWARE") != "1" {
		t.Skip("requires Linux with QEMU, OVMF and swtpm")
	}
	firmware := GuestFirmware{Mode: FirmwareUEFI, SecureBoot: true, TPM2: true}
	if !AvailableGuestFirmware().Supports(firmware) {
		t.Fatal("UEFI, Secure Boot and TPM 2.0 packages are required")
	}
	state := t.TempDir()
	vm := Definition{Version: Version, ID: NewID(), Name: "Firmware probe", VCPUs: 1, MemoryMiB: 384, DiskGiB: 1, GuestFirmware: firmware}
	startAndStopFirmwareVM(t, vm, state)

	vars, err := os.Stat(filepath.Join(state, efiState))
	if err != nil {
		t.Fatal(err)
	}
	permanent := filepath.Join(state, tpmState, "tpm2-00.permall")
	initial, err := os.ReadFile(permanent)
	if err != nil || len(initial) == 0 {
		t.Fatalf("no permanent TPM state: %v", err)
	}

	startAndStopFirmwareVM(t, vm, state)
	after, err := os.Stat(filepath.Join(state, efiState))
	if err != nil || !os.SameFile(vars, after) {
		t.Fatalf("restart replaced the EFI store: %v", err)
	}
	final, err := os.ReadFile(permanent)
	if err != nil || !bytes.Equal(initial, final) {
		t.Fatalf("restart did not reuse the permanent TPM state: %v", err)
	}
}

func startAndStopFirmwareVM(t *testing.T, vm Definition, state string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	run := t.TempDir()
	socket := filepath.Join(run, "qmp.sock")
	done := make(chan error, 1)
	go func() { done <- launch(ctx, vm, state, run, state, "tcg") }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("VM exit: %v", err)
		}
	}()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		status, err := State(ctx, socket)
		if err == nil && status.Running {
			break
		}
		select {
		case err := <-done:
			done <- err
			t.Fatal("VM exited before the QMP monitor was ready")
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
	if err := withMonitor(ctx, socket, func(m *qmp) error {
		var tpms []struct{ Model string }
		if err := m.call("query-tpm", &tpms); err != nil {
			return err
		}
		if len(tpms) != 1 || tpms[0].Model != "tpm-tis" {
			return fmt.Errorf("expected a tpm-tis device, got %v", tpms)
		}
		return m.call("quit", nil)
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		done <- err
	case <-ctx.Done():
		t.Fatalf("VM did not finish shutting down: %v", ctx.Err())
	}
}
