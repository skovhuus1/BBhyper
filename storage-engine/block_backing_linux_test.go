package storage

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"golang.org/x/sys/unix"
)

func TestBlockBackingResolvesPartitionAndMirroredMembers(t *testing.T) {
	sys := t.TempDir()
	block := func(relative, name, device string) string {
		t.Helper()
		base := filepath.Join(sys, relative)
		if err := os.MkdirAll(base, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(base, "uevent"), []byte(fmt.Sprintf("DEVNAME=%s\n", name)), 0644); err != nil {
			t.Fatal(err)
		}
		if device != "" {
			links := filepath.Join(sys, "dev", "block")
			if err := os.MkdirAll(links, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(base, filepath.Join(links, device)); err != nil {
				t.Fatal(err)
			}
		}
		return base
	}
	block("devices/pci/block/sda", "sda", "")
	first := block("devices/pci/block/sda/sda2", "sda2", "8:2")
	block("devices/pci/block/sdb", "sdb", "")
	second := block("devices/pci/block/sdb/sdb2", "sdb2", "")
	for _, part := range []string{first, second} {
		if err := os.WriteFile(filepath.Join(part, "partition"), []byte("2\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	mirror := block("devices/virtual/block/md0", "md0", "9:0")
	if err := os.Mkdir(filepath.Join(mirror, "slaves"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{first, second} {
		if err := os.Symlink(part, filepath.Join(mirror, "slaves", filepath.Base(part))); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		major, minor uint32
		want         *BlockBacking
	}{
		{8, 2, &BlockBacking{Device: "/dev/sda2", Disks: []string{"/dev/sda"}}},
		{9, 0, &BlockBacking{Device: "/dev/md0", Disks: []string{"/dev/sda", "/dev/sdb"}}},
		{0, 68, nil},
	} {
		got := blockBackingForDevice(sys, unix.Mkdev(tc.major, tc.minor))
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%d:%d got %+v, want %+v", tc.major, tc.minor, got, tc.want)
		}
	}
}
