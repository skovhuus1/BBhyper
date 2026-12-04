package compute

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestVMBootOrderArguments(t *testing.T) {
	for _, test := range []struct {
		name               string
		order              BootOrder
		media, network     bool
		disk, optical, pxe string
	}{
		{name: "legacy install", media: true, network: true, disk: "2", optical: "1"},
		{name: "legacy disk", network: true, disk: "1"},
		{name: "manual disk first", order: "disk,cdrom,network", media: true, network: true, disk: "1", optical: "2", pxe: "3"},
		{name: "manual PXE first", order: "network,cdrom,disk", media: true, network: true, disk: "3", optical: "2", pxe: "1"},
		{name: "missing optional devices", order: "network,cdrom,disk", disk: "1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			vm := Definition{Version: Version, ID: NewID(), Name: "Boot order sample", VCPUs: 1, MemoryMiB: 384, DiskGiB: 1, BootOrder: test.order}
			var iso string
			if test.media {
				iso = filepath.Join(dir, "boot.iso")
			}
			if test.network {
				vm.NetworkVLAN = 1
			}
			args, err := qemuArguments(vm, filepath.Join(dir, "system.qcow2"), filepath.Join(dir, "qmp.sock"), iso, "tcg")
			if err != nil {
				t.Fatal(err)
			}
			for _, device := range []struct{ prefix, index string }{
				{"virtio-blk-pci,", test.disk}, {"ide-cd,", test.optical}, {"virtio-net-pci,", test.pxe},
			} {
				arg := slices.IndexFunc(args, func(value string) bool { return strings.HasPrefix(value, device.prefix) })
				var index string
				if arg >= 0 {
					_, index, _ = strings.Cut(args[arg], ",bootindex=")
				}
				if index != device.index {
					t.Errorf("boot index of %s is %q, want %q", device.prefix, index, device.index)
				}
			}
		})
	}
	for _, order := range []BootOrder{"disk", "disk,cdrom,cdrom", "disk,pxe,network", "network,cdrom,disk,extra"} {
		if order.Valid() {
			t.Errorf("invalid boot order accepted: %q", order)
		}
	}
}
