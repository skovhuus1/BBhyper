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
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestNativePortableDisks(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_VM_EXPORT") != "1" {
		t.Skip("requires disposable Linux with QEMU and bubblewrap")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	run := func(tool string, args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(ctx, tool, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", tool, err, out)
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	defs, storage, groups, dest := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	raw := filepath.Join(dest, "boot.raw")
	buildGuestBoot(t, raw)
	must(os.Truncate(raw, 12<<20))
	vm, err := importLocalVM(ctx, Definition{Version: Version, ID: NewID(), Name: "Portable", VCPUs: 2, MemoryMiB: 384, DiskBus: DiskBusVirtIO}, raw, "raw", defs, storage, groups)
	must(err)
	state := filepath.Join(storage, "private", "bbhyper-guest-"+vm.ID)
	vm.DataDiskController = true
	original := map[string]string{ovaDiskName: filepath.Join(state, "disk.qcow2")}
	for _, slot := range []uint8{1, 4} {
		d := VMDataDisk{ID: NewID(), Slot: slot, SizeGiB: 1}
		vm.DataDisks[slot-1] = d
		path := filepath.Join(state, d.fileName())
		run("qemu-img", "create", "-f", "qcow2", path, "1G")
		run("qemu-io", "-f", "qcow2", "-c", fmt.Sprintf("write -P %d 1M 64k", slot), path)
		must(os.Chmod(path, 0600))
		must(unix.Setxattr(path, dataDiskIdentityAttribute, []byte(d.ID), unix.XATTR_CREATE))
		original[fmt.Sprintf("data-%d.vmdk", slot)] = path
	}
	must(writeDefinition(defs, vm, true))
	target := filepath.Join(dest, "portable.ova")
	receipt, err := exportLocalVM(ctx, vm.ID, target, defs, storage, groups)
	must(err)
	if receipt.VirtualBytes != (12<<20)+(2<<30) {
		t.Fatal(receipt)
	}
	// Import on an independent QEMU destination using only the archive.
	run("tar", "-xf", target, "-C", dest)
	read := func(name string) []byte { b, e := os.ReadFile(filepath.Join(dest, name)); must(e); return b }
	manifest := string(read(ovaMFName))
	for _, name := range []string{ovaOVFName, ovaDiskName, "data-1.vmdk", "data-4.vmdk"} {
		if !strings.Contains(manifest, fmt.Sprintf("SHA256(%s)= %x\n", name, sha256.Sum256(read(name)))) {
			t.Fatal("manifest", name)
		}
	}
	descriptor := read(ovaOVFName)
	args := []string{"-machine", "accel=tcg", "-display", "none", "-nic", "none", "-serial", "stdio", "-monitor", "none"}
	for _, name := range []string{ovaDiskName, "data-1.vmdk", "data-4.vmdk"} {
		if !bytes.Contains(descriptor, []byte(`ovf:href="`+name+`"`)) {
			t.Fatal("missing OVF reference", name)
		}
		imported := filepath.Join(dest, name+".qcow2")
		run("qemu-img", "convert", "-f", "vmdk", "-O", "qcow2", filepath.Join(dest, name), imported)
		run("qemu-img", "compare", "-f", "qcow2", "-F", "qcow2", original[name], imported)
		args = append(args, "-drive", "file="+imported+",if=virtio,format=qcow2,snapshot=on")
	}
	boot, end := context.WithTimeout(ctx, 20*time.Second)
	defer end()
	cmd := exec.CommandContext(boot, "qemu-system-x86_64", args...)
	serial, err := cmd.StdoutPipe()
	must(err)
	cmd.Stderr = os.Stderr
	must(cmd.Start())
	var marker [4]byte
	_, err = io.ReadFull(serial, marker[:])
	end()
	_ = cmd.Wait()
	if err != nil || string(marker[:]) != "BBH!" {
		t.Fatalf("guest marker %q: %v: %v", marker, err, boot.Err())
	}
	must(os.Remove(original["data-4.vmdk"]))
	failed := filepath.Join(dest, "failed.ova")
	if _, err := exportLocalVM(ctx, vm.ID, failed, defs, storage, groups); err == nil {
		t.Fatal("accepted missing last disk")
	}
	if _, err := os.Stat(failed); !os.IsNotExist(err) {
		t.Fatal("incomplete archive published")
	}
}
