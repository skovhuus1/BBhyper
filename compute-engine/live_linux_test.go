package compute

import (
	"context"

	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeLiveRollout(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_QEMU") != "1" {
		t.Skip("requires disposable Linux QEMU")
	}
	dir, err := os.MkdirTemp("/tmp", "bbh-live-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	raw := createMirrorDisk(t, filepath.Join(dir, "initial.raw"))
	if _, err = raw.WriteAt(buildDiskMirrorGuest(t), 0); err != nil {
		t.Fatal(err)
	}
	disk := filepath.Join(dir, "disk.qcow2")
	if out, err := exec.Command("qemu-img", "convert", "-f", "raw", "-O", "qcow2", raw.Name(), disk).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	block, err := fileBlock(systemDiskNode, "qcow2", disk, false, false)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 38*time.Second)
	defer cancel()
	launchVM := func(name string, incoming bool) (string, net.Conn, *exec.Cmd) {
		socket := filepath.Join(dir, name+".qmp")
		serial := socket + ".serial"
		args := []string{"-machine", "q35", "-accel", "tcg", "-m", "96", "-nodefaults", "-display", "none", "-monitor", "none", "-S", "-serial", "unix:" + serial + ",server=on,wait=off", "-qmp", "unix:" + socket + ",server=on,wait=off", "-blockdev", block, "-device", "ide-hd,bus=ide.0,drive=disk0,id=" + systemDiskDevice + ",bootindex=1"}
		if incoming {
			args = append(args, "-incoming", "defer")
		}
		cmd, err := startQEMU(ctx, args)
		if err != nil {
			t.Fatal(err)
		}
		conn := dialMirrorGuest(t, ctx, serial)
		_ = conn.SetDeadline(time.Now().Add(36 * time.Second))
		return socket, conn, cmd
	}
	source, a, one := launchVM("source", false)
	releaseSource, err := serveRolloutWriter(source, disk, "fixture", false, uint32(os.Geteuid()))
	if err != nil {
		t.Fatal(err)
	}
	defer releaseSource()
	defer a.Close()
	defer func() {
		cancel()
		if one.ProcessState == nil {
			_ = one.Wait()
		}
	}()
	expect := func(c net.Conn, b byte) {
		t.Helper()
		var reply [1]byte
		if _, err := io.ReadFull(c, reply[:]); err != nil || reply[0] != b {
			t.Fatalf("guest write %d got %d: %v", b, reply[0], err)
		}
	}
	if err = Apply(ctx, source, "resume"); err != nil {
		t.Fatal(err)
	}
	expect(a, 'B')
	_, _ = a.Write([]byte{7})
	expect(a, 7)
	target, b, two := launchVM("target", true)
	releaseTarget, err := serveRolloutWriter(target, disk, "fixture", true, uint32(os.Geteuid()))
	if err != nil {
		t.Fatal(err)
	}
	defer releaseTarget()
	defer b.Close()
	defer func() {
		cancel()
		if two.ProcessState == nil {
			_ = two.Wait()
		}
	}()
	if err = claimLiveWriter(ctx, source, disk, "fixture"); err != nil {
		t.Fatal(err)
	}
	if err = claimLiveWriter(ctx, target, disk, "fixture"); err == nil {
		t.Fatal("two concurrent writers authorized")
	}
	reader, writer := io.Pipe()
	defer reader.Close()
	result := make(chan error, 1)
	go func() { err := copyMigration(ctx, target, reader, nil); _ = reader.CloseWithError(err); result <- err }()
	_, _ = a.Write([]byte{9})
	expect(a, 9)
	start := time.Now()
	err = copyMigration(ctx, source, nil, writer)
	_ = writer.CloseWithError(err)
	if incoming := <-result; incoming != nil || err != nil {
		t.Fatalf("source %v destination %v", err, incoming)
	}
	if err = withMonitor(ctx, source, func(m *qmp) error { return m.call("quit", nil) }); err != nil {
		t.Fatal(err)
	}
	if err = one.Wait(); err != nil {
		t.Fatal(err)
	}
	releaseSource()
	handle, err := os.OpenFile(disk, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	err = lockRolloutWriter(handle, true)
	_ = handle.Close()
	if err != nil {
		t.Fatalf("exclusive ownership before destination resume: %v", err)
	}
	if err = claimLiveWriter(ctx, target, disk, "fixture"); err != nil {
		t.Fatal(err)
	}
	if err = claimLiveWriter(ctx, target, disk, "fixture"); err != nil {
		t.Fatal("retry", err)
	}
	if err = Apply(ctx, target, "resume"); err != nil {
		t.Fatal(err)
	}
	_, _ = b.Write([]byte{11})
	expect(b, 11)
	t.Logf("last source acknowledgement to first destination acknowledgement: %s", time.Since(start))
	_ = withMonitor(ctx, target, func(m *qmp) error { return m.call("quit", nil) })
	if err = two.Wait(); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("qemu-img", "convert", "-O", "raw", disk, raw.Name()+".final").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	f, err := os.Open(raw.Name() + ".final")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if readMirrorGuestValue(t, f) != 11 {
		t.Fatal("destination write missing")
	}
}
