package compute

import (
	"bufio"
	"context"
	"fmt"
	"strings"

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
func TestNativeRuntimeCheckpoint(t *testing.T) {
	for index, name := range []string{"cpu", "ram", "nic", "disk", "uart", "combined"} {
		t.Run(name, func(t *testing.T) { exerciseRuntimeFault(t, index) })
	}
}

func exerciseRuntimeFault(t *testing.T, index int) {
	if os.Getenv("BBHYPER_TEST_QEMU") != "1" {
		t.Skip("requires disposable Linux QEMU")
	}
	dir, err := os.MkdirTemp("/tmp", "bbh-live-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	raw := createMirrorDisk(t, filepath.Join(dir, "initial.raw"))
	if _, err = raw.WriteAt(buildMirrorSector(t, true), 0); err != nil {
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
		args := []string{"-machine", "q35", "-accel", "tcg", "-m", "96", "-nodefaults", "-display", "none", "-monitor", "none", "-netdev", "user,id=testnet", "-device", "e1000,netdev=testnet,addr=05.0,id=checkpointnic", "-S", "-serial", "unix:" + serial + ",server=on,wait=off", "-qmp", "unix:" + socket + ",server=on,wait=off", "-blockdev", block, "-device", "ide-hd,bus=ide.0,drive=disk0,id=" + systemDiskDevice + ",bootindex=1"}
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

	sample := func(c net.Conn, want byte) {
		t.Helper()
		if _, e := c.Write([]byte{0x7f}); e != nil {
			t.Fatal(e)
		}
		for pos, item := range []string{"cpu", "ram", "nic", "disk", "uart"} {
			want := want
			if want == 9 && index < 5 && pos != index {
				want = 7
			}
			var got [1]byte
			if _, e := io.ReadFull(c, got[:]); e != nil || got[0] != want {
				t.Fatalf("%s=%d want %d err=%v", item, got[0], want, e)
			}
		}
	}
	sample(a, 7)
	tag := "bbh-ft-" + strings.Repeat("a", 64)
	if err = runtimeCheckpoint(ctx, source, tag, "save"); err != nil {
		t.Fatal("save", err)
	}
	if err = runtimeCheckpoint(ctx, source, tag, "restore"); err == nil {
		t.Fatal("rolled back running VM")
	}
	command := byte(9)
	if index < 5 {
		command = byte(0x70 + index)
	}
	if _, err = a.Write([]byte{command}); err != nil {
		t.Fatal(err)
	}
	expect(a, 9)
	sample(a, 9)
	competing, err := os.OpenFile(disk, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer competing.Close()
	if lockRolloutWriter(competing, true) == nil {
		t.Fatal("two writers before fault")
	}
	fault := time.Now()
	if err = one.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if one.Wait() == nil {
		t.Fatal("fault injection failed")
	}
	releaseSource()
	target, b, two := launchVM("checkpoint", false)
	defer b.Close()
	defer func() {
		cancel()
		if two.ProcessState == nil {
			_ = two.Wait()
		}
	}()
	releaseTarget, e := serveRolloutWriter(target, disk, "fixture", false, uint32(os.Geteuid()))
	if e != nil {
		t.Fatal(e)
	}
	defer releaseTarget()
	if lockRolloutWriter(competing, true) == nil {
		t.Fatal("stale writer acquired disk")
	}
	if e = runtimeCheckpoint(ctx, target, tag, "restore"); e != nil {
		t.Fatal("restore", e)
	}
	if e = Apply(ctx, target, "resume"); e != nil {
		t.Fatal(e)
	}
	sample(b, 7)
	t.Logf("CPU, RAM, NIC, disk and UART restored after process loss in %s; 1 acknowledged operation rolled back; disk write lost=%t", time.Since(fault), index == 3 || index == 5)
	if _, e = b.Write([]byte{11}); e != nil {
		t.Fatal(e)
	}
	expect(b, 11)
	sample(b, 11)
	if e = runtimeCheckpoint(ctx, target, tag, "forget"); e != nil {
		t.Fatal(e)
	}
	if e = runtimeCheckpoint(ctx, target, tag, "forget"); e == nil {
		t.Fatal("expired checkpoint still present")
	}
}

func TestCheckpointRecoveryIntent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gate", "vm")
	for _, step := range []struct {
		tag, action string
		ok          bool
	}{
		{"A", "load-armed", false}, {"A", "arm", true}, {"A", "arm", true}, {"B", "arm", false}, {"B", "cancel", false}, {"A", "load-armed", true}, {"A", "cancel", true}, {"A", "load-armed", false},
	} {
		if e := checkpointIntent(path, step.tag, step.action); (e == nil) != step.ok {
			t.Fatal(step, e)
		}
	}
}

// Two independent Linux kernels exchange ICMP over a loopback-only Ethernet
// link. Only the local guest is restored; its peer never rolls back.
func TestNativeRuntimeCheckpointNetwork(t *testing.T) {
	lab := os.Getenv("BBHYPER_CHECKPOINT_LAB")
	if lab == "" {
		t.Skip("requires disposable Linux guest images")
	}
	dir, e := os.MkdirTemp("/tmp", ".ft-")
	if e != nil {
		t.Fatal(e)
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(t.Context(), 130*time.Second)
	defer cancel()
	addr := func() string {
		pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer pc.Close()
		return pc.LocalAddr().String()
	}
	first, second := addr(), addr()
	for first == second {
		second = addr()
	}
	disk := filepath.Join(dir, "disk.qcow2")
	if out, e := exec.Command("qemu-img", "create", "-f", "qcow2", disk, "128M").CombinedOutput(); e != nil {
		t.Fatal(e, string(out))
	}
	block, e := fileBlock(systemDiskNode, "qcow2", disk, false, false)
	if e != nil {
		t.Fatal(e)
	}
	launch := func(name string, peer bool) (string, net.Conn, *exec.Cmd) {
		local, remote, num := first, second, 1
		if peer {
			local, remote, num = second, first, 2
		}
		sock := filepath.Join(dir, name)
		args := []string{"-machine", "q35", "-accel", "tcg", "-nodefaults", "-display", "none", "-m", "512", "-no-reboot", "-kernel", filepath.Join(lab, "kernel"), "-initrd", filepath.Join(lab, "initrd"), "-append", "console=ttyS0 quiet panic=1 net.ifnames=0", "-smbios", fmt.Sprintf("type=1,serial=BBHLAB-N%d", num), "-serial", "unix:" + sock + ".serial,server=on,wait=off", "-qmp", "unix:" + sock + ",server=on,wait=off", "-netdev", "socket,id=link,udp=" + remote + ",localaddr=" + local, "-device", fmt.Sprintf("virtio-net-pci,netdev=link,mac=02:00:00:00:00:0%d", num)}
		if !peer {
			args = append(args, "-S", "-blockdev", block, "-device", "ide-hd,bus=ide.0,drive=disk0,id="+systemDiskDevice)
		}
		cmd, e := startQEMU(ctx, args)
		if e != nil {
			t.Fatal(e)
		}
		conn := dialMirrorGuest(t, ctx, sock+".serial")
		_ = conn.SetDeadline(time.Now().Add(115 * time.Second))
		t.Cleanup(func() {
			conn.Close()
			if cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		})
		return sock, conn, cmd
	}
	_, _, _ = launch("peer", true)
	sock, serial, cmd := launch("source", false)
	reader := bufio.NewReader(serial)
	expect := func(marker string) {
		t.Helper()
		for {
			line, e := reader.ReadString('\n')
			if e != nil {
				t.Fatalf("expected %s: %v", marker, e)
			}
			if strings.TrimSpace(line) == marker {
				return
			}
			t.Log(strings.TrimSpace(line))
		}
	}
	ping := func(n int) {
		t.Helper()
		if _, e := io.WriteString(serial, "ping\n"); e != nil {
			t.Fatal(e)
		}
		expect(fmt.Sprintf("BBH_ACK_%d", n))
	}
	writer := func(socket string) func() {
		release, e := serveRolloutWriter(socket, disk, "net", false, uint32(os.Geteuid()))
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(release)
		f, e := os.OpenFile(disk, os.O_RDWR, 0)
		if e != nil {
			t.Fatal(e)
		}
		defer f.Close()
		if lockRolloutWriter(f, true) == nil {
			t.Fatal("second writer")
		}
		return release
	}
	release := writer(sock)
	if e = Apply(ctx, sock, "resume"); e != nil {
		t.Fatal(e)
	}
	expect("BBH_READY")
	ping(1)
	tag := "bbh-ft-" + strings.Repeat("b", 64)
	if e = runtimeCheckpoint(ctx, sock, tag, "save"); e != nil {
		t.Fatal(e)
	}
	ping(2)
	fault := time.Now()
	if e = cmd.Process.Kill(); e != nil || cmd.Wait() == nil {
		t.Fatal("process fault failed", e)
	}
	release()
	sock, serial, _ = launch("recovered", false)
	reader = bufio.NewReader(serial)
	writer(sock)
	if e = runtimeCheckpoint(ctx, sock, tag, "restore"); e != nil {
		t.Fatal(e)
	}
	if e = Apply(ctx, sock, "resume"); e != nil {
		t.Fatal(e)
	}
	ping(2)
	ping(3)
	t.Logf("BBH_NETWORK_RECOVERED_OK link and addressing restored, one acknowledged ping rolled back, two fresh replies in %s", time.Since(fault))
}
