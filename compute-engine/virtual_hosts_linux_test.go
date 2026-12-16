package compute

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Operated only through the serial port of two isolated Linux test machines.
// The shared virtual block device carries a preallocated QCOW2 guest disk.
func TestVirtualRolloutNode(t *testing.T) {
	node := os.Getenv("BBHYPER_ROLLOUT_NODE")
	if node == "" {
		t.Skip("requires nested QEMU lab")
	}
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(b))
	}
	if (node != "BBHLAB-R1" && node != "BBHLAB-R2") || read("/sys/class/dmi/id/product_serial") != node || read("/sys/block/vda/serial") != "BBH-SHARED" {
		t.Fatal("wrong fixture")
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Second)
	defer cancel()
	const socket = "/tmp/guest.qmp"
	var cmd *exec.Cmd
	var serial net.Conn
	var listener net.Listener
	var running bool
	expect := func(value byte) {
		t.Helper()
		check(serial.SetDeadline(time.Now().Add(8 * time.Second)))
		var read [1]byte
		_, err := io.ReadFull(serial, read[:])
		check(err)
		if read[0] != value {
			t.Fatalf("write %d got %d", value, read[0])
		}
	}
	stop := func() {
		check(withMonitor(ctx, socket, func(m *qmp) error { return m.call("quit", nil) }))
		check(cmd.Wait())
		cmd = nil
		serial.Close()
		running = false
	}
	launch := func(incoming bool) {
		if cmd != nil {
			t.Fatal("double start")
		}
		block, err := qemuBlock(systemDiskNode, "qcow2", "host_device", "/dev/vda", false, false)
		check(err)
		args := []string{"-machine", "q35", "-accel", "tcg", "-m", "96", "-nodefaults", "-display", "none", "-monitor", "none", "-S", "-serial", "unix:" + socket + ".serial,server=on,wait=off", "-qmp", "unix:" + socket + ",server=on,wait=off", "-blockdev", block, "-device", "ide-hd,bus=ide.0,drive=disk0,id=" + systemDiskDevice + ",bootindex=1"}
		if incoming {
			args = append(args, "-incoming", "defer")
		}
		cmd, err = startQEMU(ctx, args)
		check(err)
		short, stopDial := context.WithTimeout(ctx, 6*time.Second)
		defer stopDial()
		serial = dialMirrorGuest(t, short, socket+".serial")
		if !incoming {
			check(Apply(ctx, socket, "resume"))
			expect('B')
			running = true
		}
	}
	fmt.Println("LAB READY", node, os.Getenv("BBHYPER_ROLLOUT_VERSION"), read("/proc/sys/kernel/random/boot_id"), liveProfile(Definition{}))
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		action := strings.TrimSpace(in.Text())
		switch action {
		case "boot":
			launch(false)
		case "receive":
			launch(true)
			var err error
			listener, err = net.Listen("tcp4", "192.0.2.2:8601")
			check(err)
			fmt.Println("LAB listening")
			conn, err := listener.Accept()
			check(err)
			check(conn.SetDeadline(time.Now().Add(24 * time.Second)))
			check(copyMigration(ctx, socket, conn, nil))
			conn.Close()
			listener.Close()
		case "send":
			if !running {
				t.Fatal("source not running")
			}
			conn, err := net.DialTimeout("tcp4", "192.0.2.2:8601", 5*time.Second)
			check(err)
			check(conn.SetDeadline(time.Now().Add(24 * time.Second)))
			check(copyMigration(ctx, socket, nil, conn))
			conn.Close()
			stop()
		case "resume":
			check(migrationFinished(ctx, socket, true))
			check(Apply(ctx, socket, "resume"))
			running = true
		case "stop":
			stop()
		case "pause", "unpause":
			op := "pause"
			if action == "unpause" {
				op = "resume"
			}
			check(Apply(ctx, socket, op))
			state, err := State(ctx, socket)
			check(err)
			if state.Running != (action == "unpause") {
				t.Fatal("unexpected power state", state)
			}
			running = state.Running
		case "during":
			if !running {
				t.Fatal("no workload during reboot")
			}
			finished := make(chan bool, 1)
			go func() { finished <- in.Scan() && strings.TrimSpace(in.Text()) == "finish" }()
			fmt.Println("LAB writing")
			writes := 0
		work:
			for {
				select {
				case ok := <-finished:
					if !ok || writes < 10 {
						t.Fatal("insufficient confirmed writes across reboot", writes)
					}
					fmt.Println("verified writes during reboot", writes)
					break work
				default:
					v := byte(writes%64 + 1)
					check(serial.SetDeadline(time.Now().Add(4 * time.Second)))
					_, err := serial.Write([]byte{v})
					check(err)
					expect(v)
					writes++
					time.Sleep(10 * time.Millisecond)
				}
			}
		case "load":
			if !running {
				t.Fatal("no running guest")
			}
			for v := byte(1); v <= 64; v++ {
				check(serial.SetDeadline(time.Now().Add(4 * time.Second)))
				_, err := serial.Write([]byte{v})
				check(err)
				expect(v)
			}
		case "empty":
			if cmd != nil || running {
				t.Fatal("host not evacuated")
			}
		case "reboot":
			if cmd != nil {
				t.Fatal("unsafe reboot")
			}
			fmt.Println("LAB reboot")
			return
		default:
			t.Fatal("unknown lab command", action)
		}
		fmt.Println("LAB", action)
	}
	t.Fatal("lost controller")
}
