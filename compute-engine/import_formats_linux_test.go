package compute

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Generated format fixtures, not a connection to a vendor control plane.
func TestNativeImportFormats(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_VM_EXPORT") != "1" {
		t.Skip("requires disposable Linux, bubblewrap and QEMU")
	}
	for _, format := range []string{"vmdk", "vhdx", "qcow2", "xva"} {
		t.Run(format, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
			defer cancel()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			run := func(tool string, args ...string) {
				t.Helper()
				if out, err := exec.CommandContext(ctx, tool, args...).CombinedOutput(); err != nil {
					t.Fatalf("%s: %v %s", tool, err, out)
				}
			}
			base, defs, storage, groups := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
			raw := filepath.Join(base, "boot.raw")
			buildGuestBoot(t, raw)
			size := 8 << 20
			if format == "xva" {
				size = 3*xvaChunkSize + 512
			}
			must(os.Truncate(raw, int64(size)))
			data, err := os.ReadFile(raw)
			must(err)
			copy(data[size-512:], "BBHyper last sector")
			must(os.WriteFile(raw, data, 0600))
			source := filepath.Join(base, "fixture."+format)
			if format == "xva" {
				must(os.WriteFile(source, xvaTestArchive(t, xvaTestMetadata(size, "bios"), data, "xva", false), 0600))
			} else {
				run("qemu-img", "convert", "-f", "raw", "-O", format, raw, source)
				must(os.Chmod(source, 0600))
			}
			checksum := func() [32]byte { b, e := os.ReadFile(source); must(e); return sha256.Sum256(b) }
			original := checksum()
			input := Definition{Version: Version, ID: NewID(), Name: "Format test", VCPUs: 2, MemoryMiB: 384, DiskBus: DiskBusVirtIO, NICModel: NICVirtIO}
			vm, err := importLocalVM(ctx, input, source, format, defs, storage, groups)
			must(err)
			saved, err := Load(defs, vm.ID)
			must(err)
			recorded := vm.ImportedDisk.SourceFormat
			if vm.ImportedDisk.PackageFormat != "" {
				recorded = vm.ImportedDisk.PackageFormat
			}
			if saved != vm || vm.VCPUs != 2 || vm.MemoryMiB != 384 || vm.NICModel.Effective() != NICVirtIO || vm.SystemDiskBytes() != uint64(size) || recorded != format {
				t.Fatal("import settings or receipt differ", vm)
			}
			target := filepath.Join(storage, "private", "bbhyper-guest-"+vm.ID, "disk.qcow2")
			run("qemu-img", "compare", "-f", "raw", "-F", "qcow2", raw, target)
			if original != checksum() {
				t.Fatal("source changed")
			}
			must(os.Rename(source, source+".offline"))
			for attempt := 0; attempt < 2; attempt++ {
				boot, stop := context.WithTimeout(ctx, 12*time.Second)
				socket := filepath.Join(base, fmt.Sprintf("q%d", attempt))
				cmd := exec.CommandContext(boot, "qemu-system-x86_64", "-qmp", "unix:"+socket+",server=on,wait=off", "-machine", "accel=tcg", "-display", "none", "-monitor", "none", "-serial", "stdio", "-smp", fmt.Sprint(vm.VCPUs), "-m", fmt.Sprint(vm.MemoryMiB), "-netdev", "user,id=lan,restrict=on", "-device", "virtio-net-pci,netdev=lan,id=importnic", "-drive", "file="+target+",if=virtio,format=qcow2,snapshot=on")
				serial, err := cmd.StdoutPipe()
				must(err)
				cmd.Stderr = os.Stderr
				if err := cmd.Start(); err != nil {
					stop()
					t.Fatal(err)
				}
				marker := make([]byte, 4)
				_, err = io.ReadFull(serial, marker)
				if err == nil {
					err = withMonitor(boot, socket, func(q *qmp) error {
						var cpus []struct {
							Index int `json:"cpu-index"`
						}
						var memory struct {
							Base uint64 `json:"base-memory"`
						}
						var buses []struct {
							Devices []struct {
								Name string                          `json:"qdev_id"`
								ID   struct{ Vendor, Device uint16 } `json:"id"`
							} `json:"devices"`
						}
						if e := q.call("query-cpus-fast", &cpus); e != nil {
							return e
						}
						if e := q.call("query-memory-size-summary", &memory); e != nil {
							return e
						}
						if e := q.call("query-pci", &buses); e != nil {
							return e
						}
						if len(cpus) != int(vm.VCPUs) || memory.Base != uint64(vm.MemoryMiB)<<20 {
							return fmt.Errorf("unexpected running guest resources: %d CPUs and %d bytes", len(cpus), memory.Base)
						}
						for _, bus := range buses {
							for _, d := range bus.Devices {
								if d.Name == "importnic" && d.ID.Vendor == 0x1af4 && (d.ID.Device == 0x1000 || d.ID.Device == 0x1041) {
									return nil
								}
							}
						}
						return fmt.Errorf("missing running guest network adapter: %+v", buses)
					})
				}
				stop()
				_ = cmd.Wait()
				if err != nil || !bytes.Equal(marker, []byte("BBH!")) {
					t.Fatalf("boot %d %q: %v", attempt, marker, err)
				}
			}
		})
	}
}
