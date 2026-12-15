package compute

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNativeVMBootOrder(t *testing.T) {
	iso := os.Getenv("BBHYPER_TEST_RESTORE_GUEST")
	if iso == "" {
		t.Skip("requires the Linux guest-agent fixture")
	}
	for _, test := range []struct {
		name  string
		order BootOrder
		mark  byte
	}{
		{"disk", "disk,cdrom,network", 'D'},
		{"optical", "cdrom,disk,network", 0},
		{"network", "network,disk,cdrom", 'N'},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			dir, err := os.MkdirTemp("", "bbh-boot-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(dir)
			// The boot sector and PXE program each emit a distinct byte to
			// QEMU's debug port and halt. Neither touches the guest disk.
			program := func(mark byte) []byte { return []byte{0xb0, mark, 0xe6, 0xe9, 0xfa, 0xf4, 0xeb, 0xfd} }
			sector := make([]byte, 512)
			copy(sector, program('D'))
			sector[510], sector[511] = 0x55, 0xaa
			raw, disk := filepath.Join(dir, "sector.raw"), filepath.Join(dir, "vm.qcow2")
			if err := os.WriteFile(raw, sector, 0600); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.CommandContext(ctx, imageTool, "convert", "-f", "raw", "-O", "qcow2", raw, disk).CombinedOutput(); err != nil {
				t.Fatalf("convert boot sector: %v: %s", err, out)
			}
			if out, err := exec.CommandContext(ctx, imageTool, "resize", disk, "64M").CombinedOutput(); err != nil {
				t.Fatalf("size boot disk: %v: %s", err, out)
			}
			if err := os.WriteFile(filepath.Join(dir, "boot.nbp"), program('N'), 0600); err != nil {
				t.Fatal(err)
			}
			monitor, trace := filepath.Join(dir, "qmp.sock"), filepath.Join(dir, "boot.log")
			vm := Definition{Version: Version, ID: NewID(), Name: "Boot order fixture", VCPUs: 1, MemoryMiB: 384,
				DiskGiB: 1, NetworkVLAN: 1, GuestAgentEnabled: true, BootOrder: test.order}
			boot := func(mark byte) {
				t.Helper()
				if err := os.Remove(trace); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				args, err := qemuArguments(vm, disk, monitor, iso, "tcg")
				if err != nil {
					t.Fatal(err)
				}
				adapter := slices.IndexFunc(args, func(arg string) bool { return strings.HasPrefix(arg, "tap,id=guestnet,") })
				if adapter == -1 {
					t.Fatal("VM netdev missing")
				}
				args[adapter] = "user,id=guestnet,restrict=on,tftp=" + dir + ",bootfile=boot.nbp"
				args = append(args, "-debugcon", "file:"+trace)
				guest, err := startQEMU(ctx, args)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = guest.Process.Kill(); _ = guest.Wait() }()
				for ctx.Err() == nil {
					marker, _ := os.ReadFile(trace)
					if len(marker) != 0 {
						if mark == 0 || !slices.Contains(marker, mark) {
							t.Fatalf("booted the wrong device: %q", marker)
						}
						return
					}
					if mark == 0 {
						report, err := readGuestAgent(ctx, vm, monitor, false)
						if err == nil && report.State == GuestAgentResponsive {
							return
						}
					}
					time.Sleep(100 * time.Millisecond)
				}
				t.Fatal("the preferred boot device did not start")
			}
			boot(test.mark)
			if test.mark == 'N' {
				// Keep the PXE server and installation media available on restart.
				// Changing just the boot order must select this VM's system disk.
				before := vm.Revision()
				vm.BootOrder = "disk,network,cdrom"
				if vm.Revision() == before {
					t.Fatal("boot order did not change revision")
				}
				boot('D')
				t.Log("BBHYPER_PXE_TO_SYSTEM_DISK_OK")
			}
		})
	}
}
