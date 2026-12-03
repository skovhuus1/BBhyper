//go:build linux

package compute

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeDiskMirror(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_QEMU") != "1" {
		t.Skip("run with BBHYPER_TEST_QEMU=1 on Linux with QEMU and binutils")
	}
	dir := t.TempDir()
	object, sector := filepath.Join(dir, "boot.o"), filepath.Join(dir, "boot.bin")
	for _, step := range [][]string{
		{"as", "--32", "-o", object, "testdata/live-disk-guest.s"},
		{"ld", "-m", "elf_i386", "-Ttext", "0x7c00", "--oformat", "binary", "-o", sector, object},
	} {
		if output, err := exec.CommandContext(t.Context(), step[0], step[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", step[0], err, output)
		}
	}
	boot, err := os.ReadFile(sector)
	if err != nil || len(boot) != 512 {
		t.Fatalf("invalid guest boot sector (%d bytes): %v", len(boot), err)
	}
	cases := []struct {
		name        string
		awaitMirror bool
		cutover     bool
	}{
		{"cutover", true, true},
		{"cancel-copying", false, false},
		{"cancel-ready", true, false},
	}
	for _, scenario := range cases {
		t.Run(scenario.name, func(t *testing.T) {
			testNativeDiskMirror(t, boot, scenario.awaitMirror, scenario.cutover)
		})
	}
}

func testNativeDiskMirror(t *testing.T, boot []byte, awaitMirror, cutover bool) {
	t.Helper()
	const seedOffset = 4 << 20
	seed := bytes.Repeat([]byte{0x6d, 0x11, 0x9c, 0xc3}, (2<<20)/4)
	dir, err := os.MkdirTemp("/tmp", "bbhm-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	source := createMirrorDisk(t, filepath.Join(dir, "source.raw"))
	target := createMirrorDisk(t, filepath.Join(dir, "target.raw"))
	if _, err := source.WriteAt(boot, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := source.WriteAt(seed, seedOffset); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "qmp.sock")
	serial := serialSocketForMonitor(socket)
	sourceBlock, err := fileBlock(systemDiskNode, "raw", zfsSystemDiskPath, false, false)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd, err := startQEMU(ctx, []string{
		"-machine", "q35", "-accel", "tcg", "-m", "96", "-nodefaults", "-display", "none", "-monitor", "none", "-S",
		"-serial", "unix:" + serial + ",server=on,wait=off", "-qmp", "unix:" + socket + ",server=on,wait=off",
		"-add-fd", "fd=3,set=3,opaque=source", "-blockdev", sourceBlock,
		"-device", "ide-hd,bus=ide.0,drive=disk0,id=bootdisk,bootindex=1",
	}, source)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	}()
	guest := dialMirrorGuest(t, ctx, serial)
	defer guest.Close()
	if err := guest.SetDeadline(time.Now().Add(45 * time.Second)); err != nil {
		t.Fatal(err)
	}
	call := func(command string, arguments any, response any) {
		t.Helper()
		if err := withMonitor(ctx, socket, func(m *qmp) error {
			return m.callWith(command, arguments, response)
		}); err != nil {
			t.Fatalf("%s: %v", command, err)
		}
	}
	recv := func(expected byte) {
		t.Helper()
		var reply [1]byte
		if _, err := io.ReadFull(guest, reply[:]); err != nil || reply[0] != expected {
			t.Fatalf("guest write acknowledgement %d, want %d: %v", reply[0], expected, err)
		}
	}
	write := func(value byte) {
		t.Helper()
		if _, err := guest.Write([]byte{value}); err != nil {
			t.Fatal(err)
		}
		recv(value)
	}
	const jobID = "live-disk-test"
	type mirrorJob struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Error  string `json:"error"`
	}
	waitForJob := func(status string) mirrorJob {
		t.Helper()
		for {
			var jobs []mirrorJob
			call("query-jobs", nil, &jobs)
			if len(jobs) != 1 || jobs[0].ID != jobID {
				t.Fatalf("unexpected block jobs %+v", jobs)
			}
			job := jobs[0]
			if job.Status == status {
				return job
			}
			if status == "running" || job.Status == "concluded" || ctx.Err() != nil {
				t.Fatalf("mirror state %+v, want %s", job, status)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	verifyNode := func(expected string) {
		t.Helper()
		var blocks []blockDevice
		call("query-block", nil, &blocks)
		if len(blocks) != 1 || blocks[0].Inserted == nil || blocks[0].Inserted.Name != expected {
			t.Fatalf("unexpected guest block device: %+v", blocks)
		}
	}
	call("cont", nil, nil)
	recv('B')
	write(1)
	if err := withMonitor(ctx, socket, func(m *qmp) error {
		return m.addFileToFDSet(target, 4, "destination")
	}); err != nil {
		t.Fatal(err)
	}
	targetBlock, err := fileBlock("move-dst", "raw", "/dev/fdset/4", false, false)
	if err != nil {
		t.Fatal(err)
	}
	call("blockdev-add", json.RawMessage(targetBlock), nil)
	call("blockdev-mirror", map[string]any{
		"device": systemDiskNode, "target": "move-dst", "job-id": jobID,
		"sync": "full", "speed": 4 << 20, "auto-dismiss": false,
		"on-source-error": "report", "on-target-error": "report",
	}, nil)
	waitForJob("running")
	write(2)
	if awaitMirror {
		waitForJob("ready")
		write(3)
	} else {
		waitForJob("running")
	}
	verifyNode(systemDiskNode)
	jobArgs := map[string]string{"id": jobID}
	if cutover {
		call("stop", nil, nil)
		call("job-complete", jobArgs, nil)
		if job := waitForJob("concluded"); job.Error != "" {
			t.Fatalf("mirror failed: %s", job.Error)
		}
		verifyNode("move-dst")
		call("cont", nil, nil)
	} else {
		call("job-cancel", jobArgs, nil)
		waitForJob("concluded")
		verifyNode(systemDiskNode)
		call("blockdev-del", map[string]string{"node-name": "move-dst"}, nil)
		call("remove-fd", map[string]int{"fdset-id": 4}, nil)
	}
	call("job-dismiss", jobArgs, nil)
	write(4)
	call("quit", nil, nil)
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if cutover {
		verifyMirrorDisk(t, source, 3, seed, seedOffset)
		verifyMirrorDisk(t, target, 4, seed, seedOffset)
	} else {
		verifyMirrorDisk(t, source, 4, seed, seedOffset)
		if readMirrorGuestValue(t, target) == 4 {
			t.Fatal("canceled mirror still receives guest writes")
		}
	}
}

func createMirrorDisk(t *testing.T, path string) *os.File {
	t.Helper()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	if err := file.Truncate(32 << 20); err != nil {
		t.Fatal(err)
	}
	return file
}

func dialMirrorGuest(t *testing.T, ctx context.Context, socket string) net.Conn {
	t.Helper()
	dialer := net.Dialer{}
	for {
		conn, err := dialer.DialContext(ctx, "unix", socket)
		if err == nil {
			return conn
		}
		if ctx.Err() != nil {
			t.Fatal(err)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func verifyMirrorDisk(t *testing.T, image *os.File, want uint16, seed []byte, offset int64) {
	t.Helper()
	if got := readMirrorGuestValue(t, image); got != want {
		t.Fatalf("%s received guest write %d, want %d", image.Name(), got, want)
	}
	data := make([]byte, len(seed))
	if _, err := image.ReadAt(data, offset); err != nil || !bytes.Equal(data, seed) {
		t.Fatalf("%s did not retain the seed data: %v", image.Name(), err)
	}
}

func readMirrorGuestValue(t *testing.T, image *os.File) uint16 {
	t.Helper()
	var counter [2]byte
	if _, err := image.ReadAt(counter[:], 8*512); err != nil {
		t.Fatal(err)
	}
	return binary.LittleEndian.Uint16(counter[:])
}
