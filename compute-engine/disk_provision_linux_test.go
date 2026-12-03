package compute

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestNativeThinSystemDisk(t *testing.T) {
	image := os.Getenv("BBHYPER_TEST_DISK_IO_ISO")
	if image == "" {
		t.Skip("requires the Linux disk I/O probe guest ISO")
	}
	image, err := filepath.Abs(image)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("allocation and guest discard", func(t *testing.T) {
		ctx, socket, disk, serial := launchDiskIOProbe(t, image, DiskLimits{})
		scanner := bufio.NewScanner(io.LimitReader(serial, 1024*1024))
		awaitDiskIOReady(t, scanner)
		state, err := StateWithSystemDisk(ctx, socket)
		if err != nil || state.SystemDiskDiscard == nil || !*state.SystemDiskDiscard {
			t.Fatalf("the running guest did not expose discard: %+v %v", state, err)
		}
		const logical = 1 << 30
		if err := withMonitor(ctx, socket, func(monitor *qmp) error {
			_, medium, err := managedSystemDisk(monitor, systemDiskLocation{file: disk})
			if err == nil && medium.Image.VirtualSize != logical {
				err = fmt.Errorf("unexpected virtual capacity %d", medium.Image.VirtualSize)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		allocated := func() int64 {
			t.Helper()
			info, err := os.Lstat(disk)
			if err != nil {
				t.Fatal(err)
			}
			bytes := allocatedDiskBytes(info)
			if bytes == nil {
				t.Fatal("no filesystem allocation was reported")
			}
			return *bytes
		}
		initial := allocated()
		if _, err := serial.Write([]byte("T")); err != nil {
			t.Fatal(err)
		}
		awaitDiskIOMessage(t, scanner, "BBHYPER_DISK_DISCARD_PREPARED")
		written := allocated()
		if _, err := serial.Write([]byte("D")); err != nil {
			t.Fatal(err)
		}
		awaitDiskIOMessage(t, scanner, "BBHYPER_DISK_DISCARD_VERIFIED")
		reclaimed := allocated()
		t.Logf("Logical capacity %d bytes. Allocated before writes %d, after 9 MiB of writes %d, after 8 MiB discard %d. The guest verified its remaining data.", logical, initial, written, reclaimed)
		if initial <= 0 || initial >= 4<<20 || written-initial < 9<<20 || written-reclaimed < 7<<20 || reclaimed <= initial {
			t.Fatal("physical allocation did not reflect the guest writes and discard")
		}
	})
	t.Run("virtual capacity can exceed physical space", func(t *testing.T) {
		directory := mountThinTestFilesystem(t, "8m")
		available, err := diskAvailableBytes(directory)
		if err != nil || available >= 1<<30 {
			t.Fatalf("invalid fixture capacity %d: %v", available, err)
		}
		disk := filepath.Join(directory, "disk.qcow2")
		if err := provisionDisk(t.Context(), disk, 1); err != nil {
			t.Fatalf("a sparse disk did not fit despite space for its metadata: %v", err)
		}
		info, err := os.Stat(disk)
		if err != nil {
			t.Fatal(err)
		}
		allocated := allocatedDiskBytes(info)
		if allocated == nil || *allocated <= 0 || uint64(*allocated) > available {
			t.Fatalf("invalid metadata allocation: %v", allocated)
		}
		t.Logf("Created a 1 GiB thin disk on a filesystem with %d bytes available. It occupied %d bytes.", available, *allocated)
	})
	t.Run("capacity refusal", func(t *testing.T) {
		directory := mountThinTestFilesystem(t, "128k")
		protected := filepath.Join(directory, "existing.txt")
		if err := os.WriteFile(protected, []byte("existing data"), 0600); err != nil {
			t.Fatal(err)
		}
		disk := filepath.Join(directory, "disk.qcow2")
		if err := provisionDisk(t.Context(), disk, 1); !errors.Is(err, ErrDiskCapacity) {
			t.Fatalf("expected a precise capacity refusal: %v", err)
		}
		files, err := os.ReadDir(directory)
		if err != nil || len(files) != 1 || files[0].Name() != filepath.Base(protected) {
			t.Fatalf("the refused allocation changed the directory: %+v %v", files, err)
		}
		data, err := os.ReadFile(protected)
		if err != nil || string(data) != "existing data" {
			t.Fatalf("the refused allocation changed existing data: %q %v", data, err)
		}
	})
}

func mountThinTestFilesystem(t *testing.T, size string) string {
	t.Helper()
	directory := t.TempDir()
	if err := unix.Mount("tmpfs", directory, "tmpfs", 0, "size="+size+",mode=0700"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := unix.Unmount(directory, 0); err != nil {
			t.Error(err)
		}
	})
	return directory
}
