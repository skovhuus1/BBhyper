//go:build linux

package compute

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"virtualization-platform/storage-engine"
)

func TestNativeDiskMirror(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_QEMU") != "1" {
		t.Skip("run with BBHYPER_TEST_QEMU=1 on Linux with QEMU and binutils")
	}
	boot := buildDiskMirrorGuest(t)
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

func buildDiskMirrorGuest(t *testing.T) []byte { return buildMirrorSector(t, false) }
func buildMirrorSector(t *testing.T, checkpoint bool) []byte {
	t.Helper()
	dir := t.TempDir()
	object, sector := filepath.Join(dir, "boot.o"), filepath.Join(dir, "boot.bin")
	assembler := []string{"as", "--32"}
	if checkpoint {
		assembler = append(assembler, "--defsym", "BBH_CHECKPOINT=1")
	}
	for _, step := range [][]string{
		append(assembler, "-o", object, "testdata/live-disk-guest.s"),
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
	return boot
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
		"-add-fd", "fd=3,set=3,opaque=51", "-blockdev", sourceBlock,
		"-device", "ide-hd,bus=ide.0,drive=disk0,id=" + systemDiskDevice + ",bootindex=1",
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
	const operation = "7e50c38f-3ef0-400e-8e37-75b4f58841f3"
	jobID := mirrorJobID(operation)
	waitForJob := func(status string) diskMirrorJob {
		t.Helper()
		for {
			var jobs []diskMirrorJob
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
	mirror, err := systemDiskMirrorPlan(ctx, socket, operation, "51", "52")
	if err != nil {
		t.Fatal(err)
	}
	if err := mirror.startTransfer(ctx, socket, "file", false, 4<<20, func() (*os.File, error) {
		return os.OpenFile(target.Name(), os.O_RDWR, 0)
	}); err != nil {
		t.Fatal(err)
	}
	waitForJob("running")
	if err := mirror.startTransfer(ctx, socket, "file", false, 4<<20, func() (*os.File, error) {
		t.Fatal("retry attempted to reopen an attached descriptor")
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	write(2)
	if awaitMirror {
		if err := mirror.waitTransferReady(ctx, socket); err != nil {
			t.Fatal(err)
		}
		write(3)
	} else {
		waitForJob("running")
	}
	verifyNode(systemDiskNode)
	if cutover {
		definitions := filepath.Join(dir, "definitions")
		before := Definition{
			Version: ZFSVolumeVersion, ID: NewID(), Name: "Live disk mirror fixture", VCPUs: 1, MemoryMiB: 96, DiskGiB: 1,
			ZFSVolume: storage.VMVolumeRef{PoolGUID: "1", VolumeGUID: "51"},
		}
		if err := Save(definitions, before); err != nil {
			t.Fatal(err)
		}
		receipt := StorageMoveReceipt{
			OperationID: operation, PreviousRevision: before.Revision(), CheckpointGUID: "80",
			Source: before.ZFSVolume, Destination: storage.VMVolumeRef{PoolGUID: "2", VolumeGUID: "52"},
		}
		if err := mirror.pivotPaused(ctx, socket); !errors.Is(err, errDiskMirrorUnconfirmed) {
			t.Fatalf("the running guest allowed pivot: %v", err)
		}
		call("stop", nil, nil)
		stale := receipt
		stale.PreviousRevision = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		if _, err := mirror.commitPausedSwitch(ctx, socket, definitions, before.ID, stale); !errors.Is(err, ErrStorageMoveConflict) {
			t.Fatalf("a stale VM revision allowed pivot: %v", err)
		}
		wrongTarget := mirror
		wrongTarget.Target.Volume = "unrelated-volume"
		if err := wrongTarget.pivotPaused(ctx, socket); !errors.Is(err, errDiskMirrorUnconfirmed) {
			t.Fatalf("the wrong target volume allowed pivot: %v", err)
		}
		verifyNode(systemDiskNode)
		if err := mirror.pivotPaused(ctx, socket); err != nil {
			t.Fatal(err)
		}
		// Reconnect before any persistent assignment, as the worker would after
		// losing the acknowledgement or exiting immediately after pivot.
		if saved, err := Load(definitions, before.ID); err != nil || saved.Revision() != before.Revision() {
			t.Fatalf("pivot changed the disk assignment before commit: %+v, %v", saved, err)
		}
		for range 2 {
			committed, err := mirror.commitPausedSwitch(ctx, socket, definitions, before.ID, receipt)
			if err != nil || committed.ZFSVolume != receipt.Destination || committed.StorageMove != receipt {
				t.Fatalf("completed pivot could not be durably acknowledged: %+v, %v", committed, err)
			}
		}
		if saved, err := Load(definitions, before.ID); err != nil || saved.ZFSVolume != receipt.Destination || saved.StorageMove != receipt {
			t.Fatalf("disk assignment was not persisted: %+v, %v", saved, err)
		}
		verifyNode(mirror.Target.Node)
		if err := mirror.cancelTransfer(ctx, socket); !errors.Is(err, errDiskMirrorUnconfirmed) {
			t.Fatalf("canceling after cutover was not rejected: %v", err)
		}
		for range 2 {
			if err := mirror.finishTransfer(ctx, socket); err != nil {
				t.Fatal(err)
			}
		}
		next, err := systemDiskMirrorPlan(ctx, socket, NewID(), "52", "53")
		if err != nil || next.Source != mirror.Target || next.Target.Set != mirror.Source.Set {
			t.Fatalf("the next live move did not reuse the released descriptor set: %+v, %v", next, err)
		}
		var paused Status
		call("query-status", nil, &paused)
		if paused.State != "paused" || paused.Running {
			t.Fatalf("QEMU continued before the disk assignment was durable: %+v", paused)
		}
		call("cont", nil, nil)
		location := systemDiskLocation{volume: receipt.Destination.VolumeGUID}
		limits := DiskLimits{ReadIOPS: 128, WriteIOPS: 96}
		if err := setLiveDiskLimits(ctx, socket, systemDiskLocation{volume: receipt.Source.VolumeGUID}, limits, false); !errors.Is(err, ErrDiskLimitsUnsupported) {
			t.Fatalf("limits could be applied using the old disk identity: %v", err)
		}
		if err := setLiveDiskLimits(ctx, socket, location, limits, false); err != nil {
			t.Fatalf("set limits on the new disk: %v", err)
		}
		if err := resizeLiveDisk(ctx, socket, location, 32<<20, 48<<20); err != nil {
			t.Fatalf("grow the newly attached disk: %v", err)
		}
	} else {
		for range 2 {
			if err := mirror.cancelTransfer(ctx, socket); err != nil {
				t.Fatal(err)
			}
		}
		verifyNode(systemDiskNode)
	}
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
	if _, err := image.ReadAt(data, offset); err != nil || sha256.Sum256(data) != sha256.Sum256(seed) {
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
