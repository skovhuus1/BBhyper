package compute

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeDiskLimits(t *testing.T) {
	image := os.Getenv("BBHYPER_TEST_DISK_IO_ISO")
	if image == "" {
		t.Skip("requires the Linux disk I/O probe guest ISO")
	}
	image, err := filepath.Abs(image)
	if err != nil {
		t.Fatal(err)
	}
	bandwidth := DiskLimits{ReadBytesPerSecond: 2 << 20, WriteBytesPerSecond: 3 << 20}
	operations := DiskLimits{ReadIOPS: 40, WriteIOPS: 64}

	t.Run("live", func(t *testing.T) {
		ctx, socket, disk, serial := launchDiskIOProbe(t, image, DiskLimits{})
		scanner := bufio.NewScanner(io.LimitReader(serial, 1024*1024))
		awaitDiskIOReady(t, scanner)
		baselineWrite, baselineRead := measureGuestIO(t, serial, scanner, 'W'), measureGuestIO(t, serial, scanner, 'R')
		baselineWriteIOPS, baselineReadIOPS := measureGuestIO(t, serial, scanner, 'w'), measureGuestIO(t, serial, scanner, 'r')

		if err := setLiveDiskLimits(ctx, socket, systemDiskLocation{file: disk + ".unmanaged"}, bandwidth, false); !errors.Is(err, ErrDiskLimitsUnsupported) {
			t.Fatalf("QEMU accepted a non-matching disk: %v", err)
		}
		if err := setLiveDiskLimits(ctx, socket, systemDiskLocation{file: disk}, bandwidth, false); err != nil {
			t.Fatal(err)
		}
		checkLimitedRate(t, "read bandwidth (bytes/s)", baselineRead, measureGuestIO(t, serial, scanner, 'R'), bandwidth.ReadBytesPerSecond)
		checkLimitedRate(t, "write bandwidth (bytes/s)", baselineWrite, measureGuestIO(t, serial, scanner, 'W'), bandwidth.WriteBytesPerSecond)

		if err := setLiveDiskLimits(ctx, socket, systemDiskLocation{file: disk}, operations, false); err != nil {
			t.Fatal(err)
		}
		limitedReadIOPS := measureGuestIO(t, serial, scanner, 'r')
		limitedWriteIOPS := measureGuestIO(t, serial, scanner, 'w')
		checkLimitedRate(t, "read IOPS", baselineReadIOPS, limitedReadIOPS, operations.ReadIOPS)
		checkLimitedRate(t, "write IOPS", baselineWriteIOPS, limitedWriteIOPS, operations.WriteIOPS)

		if err := setLiveDiskLimits(ctx, socket, systemDiskLocation{file: disk}, DiskLimits{}, false); err != nil {
			t.Fatal(err)
		}
		if read, write := measureGuestIO(t, serial, scanner, 'r'), measureGuestIO(t, serial, scanner, 'w'); read < 2*limitedReadIOPS || write < 2*limitedWriteIOPS {
			t.Fatalf("clearing the limits did not restore I/O rates: read %.1f, write %.1f", read, write)
		}
		if state, err := State(ctx, socket); err != nil || !state.Running {
			t.Fatalf("the guest was not still running: %+v, %v", state, err)
		}
	})

	t.Run("boot with saved limits", func(t *testing.T) {
		ctx, socket, disk, serial := launchDiskIOProbe(t, image, bandwidth)
		scanner := bufio.NewScanner(io.LimitReader(serial, 1024*1024))
		awaitDiskIOReady(t, scanner)
		if err := withMonitor(ctx, socket, func(monitor *qmp) error {
			_, medium, err := managedSystemDisk(monitor, systemDiskLocation{file: disk})
			if err == nil && medium.diskThrottle != throttleFor(bandwidth) {
				err = fmt.Errorf("unexpected launch limits: %+v", medium.diskThrottle)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		write := measureGuestIO(t, serial, scanner, 'W')
		if write > 1.35*float64(bandwidth.WriteBytesPerSecond) {
			t.Fatalf("writes after boot exceeded the saved limit: %.1f bytes/s", write)
		}
	})
}

func launchDiskIOProbe(t *testing.T, image string, limits DiskLimits) (context.Context, string, string, net.Conn) {
	t.Helper()
	dir := t.TempDir()
	machine := Definition{Version: Version, ID: NewID(), Name: "Disk I/O probe", VCPUs: 1, MemoryMiB: 384,
		DiskGiB: 1, ISO: filepath.Base(image), DiskLimits: limits}
	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	done := make(chan struct{})
	var launchErr error
	go func() {
		launchErr = launch(ctx, machine, dir, dir, filepath.Dir(image), "kvm")
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	socket := filepath.Join(dir, "qmp.sock")
	disk := filepath.Join(dir, "disk.qcow2")
	for {
		serial, err := (&net.Dialer{}).DialContext(ctx, "unix", serialSocketForMonitor(socket))
		if err == nil {
			t.Cleanup(func() { _ = serial.Close() })
			context.AfterFunc(ctx, func() { _ = serial.Close() })
			return ctx, socket, disk, serial
		}
		select {
		case <-done:
			t.Fatalf("disk I/O guest exited before opening serial: %v", launchErr)
		case <-ctx.Done():
			t.Fatal("disk I/O guest did not open its serial socket")
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func awaitDiskIOReady(t *testing.T, scanner *bufio.Scanner) {
	t.Helper()
	awaitDiskIOMessage(t, scanner, "BBHYPER_DISK_IO_READY")
}

func awaitDiskIOMessage(t *testing.T, scanner *bufio.Scanner, marker string) {
	t.Helper()
	var last string
	for scanner.Scan() {
		last = scanner.Text()
		if strings.Contains(last, marker) {
			return
		}
	}
	t.Fatalf("Linux disk I/O probe did not report %s: %v (%s)", marker, scanner.Err(), last)
}

func measureGuestIO(t *testing.T, serial net.Conn, scanner *bufio.Scanner, command byte) float64 {
	t.Helper()
	if _, err := serial.Write([]byte{command}); err != nil {
		t.Fatal(err)
	}
	for scanner.Scan() {
		line, ok := strings.CutPrefix(scanner.Text(), "BBHYPER_DISK_IO ")
		if !ok {
			continue
		}
		var mode string
		var count, size, nanos uint64
		if _, err := fmt.Sscanf(line, "%s %d %d %d", &mode, &count, &size, &nanos); err != nil || mode != string(command) || nanos == 0 || count == 0 || size == 0 {
			t.Fatalf("invalid measurement from Linux guest: %q, %v", line, err)
		}
		if command == 'R' || command == 'W' {
			count = size
		}
		return float64(count) / (float64(nanos) / 1e9)
	}
	t.Fatalf("Linux disk I/O probe returned no measurement for %c: %v", command, scanner.Err())
	return 0
}

func checkLimitedRate(t *testing.T, name string, baseline, measured float64, limit uint64) {
	t.Helper()
	t.Logf("%s before %.1f, limited %.1f, configured %d", name, baseline, measured, limit)
	if measured > 1.35*float64(limit) || measured < 0.45*float64(limit) || baseline < 2*measured {
		t.Fatalf("%s did not approach the intended limit at a clearly lower rate", name)
	}
}
