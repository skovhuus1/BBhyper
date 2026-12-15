package compute

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Require independent evidence from the running guest on both boots.
// The second launch gets a fresh runtime directory and a new swtpm process.
func TestNativeSecureBootGuest(t *testing.T) {
	image := os.Getenv("BBHYPER_TEST_ESP_DISK")
	if image == "" {
		t.Skip("requires disposable Debian signed guest disk and BIOS ISO")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	boot := func(vm Definition, state, marker string) {
		t.Helper()
		runtime := t.TempDir()
		guest, stop := context.WithTimeout(ctx, 55*time.Second)
		defer stop()
		var serial bytes.Buffer
		done := make(chan struct{})
		go func() {
			defer close(done)
			captureUbuntuSerial(guest, serialSocketForMonitor(filepath.Join(runtime, "qmp.sock")), &serial)
		}()
		err := launch(guest, vm, state, runtime, filepath.Dir(image), "kvm")
		stop()
		<-done
		if err != nil || !bytes.Contains(serial.Bytes(), []byte(marker)) {
			t.Fatalf("guest did not confirm %s: %v\n%s", marker, err, serial.String())
		}
		t.Log(marker)
	}
	vm := Definition{Version: Version, ID: NewID(), Name: "Firmware guest", VCPUs: 2, MemoryMiB: 1024, DiskGiB: 1,
		GuestFirmware: GuestFirmware{Mode: FirmwareUEFI, SecureBoot: true, TPM2: true}}
	state := t.TempDir()
	if err := prepareLaunchFirmware(state, vm); err != nil {
		t.Fatal(err)
	}
	disk := filepath.Join(state, "disk.qcow2")
	if output, err := exec.CommandContext(ctx, imageTool, "convert", "-f", "qcow2", "-O", "qcow2", image, disk).CombinedOutput(); err != nil {
		t.Fatalf("prepare test disk: %v %s", err, output)
	}
	if err := os.Chmod(disk, 0600); err != nil {
		t.Fatal(err)
	}
	boot(vm, state, "BBHYPER_SECURE_BOOT_INITIALIZED")
	boot(vm, state, "BBHYPER_SECURE_BOOT_RESTORED")
	vm.ID = NewID()
	vm.GuestFirmware = GuestFirmware{Mode: FirmwareBIOS}
	vm.ISO = "bios.iso"
	boot(vm, t.TempDir(), "BBHYPER_BIOS_BOOT_OK")
}
