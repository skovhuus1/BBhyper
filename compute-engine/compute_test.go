package compute

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
	t.Run("TCG", func(t *testing.T) { testQEMUMedia(t, "tcg") })
	t.Run("KVM", func(t *testing.T) {
		device, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
		if err != nil {
			if os.Getenv("BBHYPER_REQUIRE_KVM") == "1" {
				t.Fatalf("the runner lacks access to /dev/kvm: %v", err)
			}
			t.Skipf("the runner lacks access to /dev/kvm: %v", err)
		}
		device.Close()
		testQEMUMedia(t, "kvm")
	})
}

func TestNativeGraphicalGuest(t *testing.T) {
	image := os.Getenv("BBHYPER_TEST_GRAPHICAL_ISO")
	if image == "" {
		t.Skip("requires the Linux console probe guest ISO")
	}
	image, err := filepath.Abs(image)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	machine := Definition{Version: Version, ID: NewID(), Name: "Graphics probe", VCPUs: 1, MemoryMiB: 384, DiskGiB: 1, ISO: filepath.Base(image)}
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	stopped := make(chan error, 1)
	go func() { stopped <- launch(ctx, machine, dir, dir, filepath.Dir(image), "kvm") }()
	defer func() {
		cancel()
		<-stopped
	}()
	dialer := net.Dialer{}
	var serial net.Conn
	for ctx.Err() == nil {
		serial, err = dialer.DialContext(ctx, "unix", filepath.Join(dir, "serial.sock"))
		if err == nil {
			break
		}
		select {
		case err := <-stopped:
			stopped <- err
			t.Fatalf("graphical probe exited before serial became available: %v", err)
		case <-ctx.Done():
		case <-time.After(100 * time.Millisecond):
		}
	}
	if serial == nil {
		t.Fatal("graphical probe never opened its serial socket")
	}
	defer serial.Close()
	stop := context.AfterFunc(ctx, func() { _ = serial.Close() })
	defer stop()
	var recent []string
	verifyACPI := os.Getenv("BBHYPER_TEST_GUEST_ACPI") == "1"
	verifyDisk := os.Getenv("BBHYPER_TEST_DISK_RESIZE") == "1"
	graphicsReady, diskVerified := false, !verifyDisk
	resizeRequested := false
	socket := filepath.Join(dir, "qmp.sock")
	disk := filepath.Join(dir, "disk.qcow2")
	scanner := bufio.NewScanner(io.LimitReader(serial, 4*1024*1024))
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case !graphicsReady && strings.Contains(line, "BBHYPER_GRAPHICAL_VM_READY"):
			verifyPrivateVNC(t, ctx, graphicalSocketForMonitor(socket))
			preview, err := captureConsoleFrame(ctx, socket, t.TempDir())
			if err != nil {
				t.Fatalf("capture running guest: %v", err)
			}
			screen, err := png.Decode(bytes.NewReader(preview))
			if err != nil || screen.Bounds().Dx() < 320 || screen.Bounds().Dy() < 200 {
				t.Fatalf("invalid guest preview: %v", err)
			}
			bounds := screen.Bounds()
			origin := screen.At(bounds.Min.X, bounds.Min.Y)
			different := false
			for y := bounds.Min.Y; y < bounds.Max.Y; y += 3 {
				for x := bounds.Min.X; x < bounds.Max.X; x += 3 {
					different = different || screen.At(x, y) != origin
				}
			}
			if !different {
				t.Fatal("guest preview contains no visible detail")
			}
			t.Log("The running guest returned a recognizable PNG console preview.")
			t.Log("The Linux graphical probe booted with a keyboard and mouse.")
			graphicsReady = true
		case verifyDisk && !resizeRequested && strings.Contains(line, "BBHYPER_GUEST_DISK_READY"):
			if err := resizeLiveDisk(ctx, socket, systemDiskLocation{file: disk + ".unmanaged"}, 1<<30, 2<<30); !errors.Is(err, ErrDiskResizeUnsupported) {
				t.Fatalf("QEMU accepted a disk that does not match the managed path: %v", err)
			}
			for range 2 {
				if err := resizeLiveDisk(ctx, socket, systemDiskLocation{file: disk}, 1<<30, 2<<30); err != nil {
					t.Fatalf("online disk resize or replay failed: %v", err)
				}
			}
			if err := resizeLiveDisk(ctx, socket, systemDiskLocation{file: disk}, 1<<30, 1<<30); !errors.Is(err, ErrDiskResizeSize) {
				t.Fatalf("QEMU allowed shrinking the grown disk: %v", err)
			}
			resizeRequested = true
		case resizeRequested && strings.Contains(line, "BBHYPER_GUEST_DISK_GROWTH_VERIFIED"):
			t.Log("The running Linux guest reported 2 GiB and read back data in both the original and new disk extents.")
			diskVerified = true
		}
		if graphicsReady && diskVerified {
			if verifyACPI {
				if err := Apply(ctx, socket, "shutdown"); err != nil {
					t.Fatal(err)
				}
				select {
				case err := <-stopped:
					stopped <- err
					if err != nil {
						t.Fatalf("guest power-off failed: %v", err)
					}
					t.Log("The Linux fixture shut down cleanly after the QMP ACPI signal.")
				case <-ctx.Done():
					t.Fatal("the graphical fixture did not shut down after the ACPI signal")
				}
			}
			return
		}
		if len(recent) == 24 {
			recent = recent[1:]
		}
		recent = append(recent, line)
	}
	t.Fatalf("Linux probe did not observe the expected input devices or disk growth: %v\n%s", scanner.Err(), strings.Join(recent, "\n"))
}

func testQEMUMedia(t *testing.T, acceleration string) {
	t.Run("library", func(t *testing.T) { testQEMULifecycle(t, acceleration, false) })
	t.Run("catalog-cache", func(t *testing.T) { testQEMULifecycle(t, acceleration, true) })
}

func testQEMULifecycle(t *testing.T, acceleration string, temporary bool) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "qmp.sock")
	machine := Definition{Version: Version, ID: NewID(), Name: "QMP smoke", VCPUs: 1, MemoryMiB: 192, DiskGiB: 1, ISO: "guest.iso"}
	image := filepath.Join(dir, machine.ISO)
	buildGuestISO(t, image)
	if temporary {
		bytes, err := os.ReadFile(image)
		if err != nil {
			t.Fatal(err)
		}
		machine.ISOSHA256, machine.ISOTemporary = fmt.Sprintf("%x", sha256.Sum256(bytes)), true
		cache := filepath.Join(dir, MediaCacheName)
		if err := os.Mkdir(cache, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(image, filepath.Join(cache, machine.ISOSHA256+".iso")); err != nil {
			t.Fatal(err)
		}
	}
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
	verifyPrivateVNC(t, ctx, graphicalSocketForMonitor(socket))
	awaitGuestSerial(t, ctx, filepath.Join(dir, "serial.sock"))
	assertReadOnlyMedia(t, ctx, socket)
	t.Log("Guest executed the boot code from its read-only ISO and wrote to the serial console.")
	if err := Apply(ctx, socket, "pause"); err != nil {
		t.Fatal(err)
	}
	await("paused")
	if err := Apply(ctx, socket, "resume"); err != nil {
		t.Fatal(err)
	}
	await("running")
	if err := resetGuest(ctx, socket); err != nil {
		t.Fatal(err)
	}
	await("running")
	awaitGuestSerial(t, ctx, filepath.Join(dir, "serial.sock"))
	t.Log("Received the QMP host reset event and read the boot probe again.")
	path, err := machine.ISOFile(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ejectISO(ctx, socket, path+".other"); !errors.Is(err, ErrMediaMismatch) {
		t.Fatalf("unexpected result for a different ISO: %v", err)
	}
	assertReadOnlyMedia(t, ctx, socket)
	for range 2 {
		state, err := ejectISO(ctx, socket, path)
		if err != nil || !state.Running {
			t.Fatalf("live eject or replay failed: %v, %v", state, err)
		}
		assertReleasedISO(t, ctx, socket, path)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("eject changed the on-disk ISO: %v", err)
	}
	t.Log("Ejected the exact ISO, confirmed that QEMU released its file and replayed the action while the guest kept running.")
	if err := Apply(ctx, socket, "shutdown"); err != nil {
		t.Fatal(err)
	}
	if disk, err := os.Stat(filepath.Join(dir, "disk.qcow2")); err != nil || disk.Size() < 4 {
		t.Fatalf("managed disk was not provisioned: %v", err)
	}
}

func verifyPrivateVNC(t *testing.T, ctx context.Context, socket string) {
	t.Helper()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	version := make([]byte, len("RFB 003.008\n"))
	if _, err := io.ReadFull(conn, version); err != nil || string(version) != "RFB 003.008\n" {
		t.Fatalf("private QEMU VNC protocol returned %q: %v", version, err)
	}
}

//go:embed testdata/serial-boot.S
var guestBootSource []byte

func buildGuestISO(t *testing.T, iso string) {
	t.Helper()
	work := t.TempDir()
	tree := filepath.Join(work, "cdrom")
	if err := os.Mkdir(tree, 0755); err != nil {
		t.Fatal(err)
	}
	buildGuestBoot(t, filepath.Join(tree, "boot.img"))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, "xorriso", "-as", "mkisofs", "-quiet", "-o", iso, "-b", "boot.img", "-no-emul-boot", "-boot-load-size", "4", tree).CombinedOutput(); err != nil {
		t.Fatalf("xorriso: %v\n%s", err, output)
	}
}

func buildGuestBoot(t *testing.T, image string) {
	t.Helper()
	work := t.TempDir()
	source := filepath.Join(work, "serial-boot.S")
	if err := os.WriteFile(source, guestBootSource, 0600); err != nil {
		t.Fatal(err)
	}
	object := filepath.Join(work, "serial-boot.o")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	run := func(tool string, args ...string) {
		t.Helper()
		if output, err := exec.CommandContext(ctx, tool, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", tool, err, output)
		}
	}
	run("as", "--32", "-o", object, source)
	run("objcopy", "-O", "binary", "-j", ".text", object, image)
}

func awaitGuestSerial(t *testing.T, ctx context.Context, socket string) {
	t.Helper()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	reader := bufio.NewReader(io.LimitReader(conn, 8192))
	for {
		frame, err := reader.ReadString('!')
		if err != nil {
			t.Fatalf("no guest boot marker on the serial console: %v", err)
		}
		if frame == "BBH!" {
			return
		}
	}
}

func assertReadOnlyMedia(t *testing.T, ctx context.Context, socket string) {
	t.Helper()
	var devices []blockDevice
	if err := withMonitor(ctx, socket, func(monitor *qmp) error {
		return monitor.call("query-block", &devices)
	}); err != nil {
		t.Fatal(err)
	}
	for _, device := range devices {
		if device.Inserted != nil && device.Inserted.Name == installationBlockNode {
			if !device.Inserted.ReadOnly {
				t.Fatal("attached ISO was writable")
			}
			return
		}
	}
	t.Fatal("QEMU did not report the attached ISO")
}

func assertReleasedISO(t *testing.T, ctx context.Context, socket, path string) {
	t.Helper()
	if err := withMonitor(ctx, socket, func(monitor *qmp) error {
		var nodes []blockMedium
		if err := monitor.call("query-named-block-nodes", &nodes); err != nil {
			return err
		}
		for _, node := range nodes {
			if node.Name == installationBlockNode || node.File == path {
				return fmt.Errorf("ISO is still open in QEMU: %v", node)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
