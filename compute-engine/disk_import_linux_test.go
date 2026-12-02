package compute

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestNativeDiskConversion(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_DISK_IMPORT") != "1" {
		t.Skip("requires Debian with qemu-img and bubblewrap")
	}
	dir := t.TempDir()
	raw := filepath.Join(dir, "source.raw")
	const capacity = 8 << 20
	contents := make([]byte, capacity)
	copy(contents[512:], "first partition")
	copy(contents[capacity-512:], "last sector")
	if err := os.WriteFile(raw, contents, 0600); err != nil {
		t.Fatal(err)
	}
	qemu := func(t *testing.T, args ...string) {
		t.Helper()
		if output, err := exec.CommandContext(t.Context(), imageTool, args...).CombinedOutput(); err != nil {
			t.Fatalf("qemu-img %s: %v: %s", args[0], err, output)
		}
	}
	for _, entry := range []struct {
		name, format, driver, options string
	}{
		{name: "raw", format: "raw", driver: "raw"},
		{name: "qcow2", format: "qcow2", driver: "qcow2"},
		{name: "vhd", format: "vhd", driver: "vpc", options: "force_size=on"},
		{name: "vhdx", format: "vhdx", driver: "vhdx"},
		{name: "sparse-vmdk", format: "vmdk", driver: "vmdk", options: "subformat=monolithicSparse"},
		{name: "stream-vmdk", format: "vmdk", driver: "vmdk", options: "subformat=streamOptimized"},
	} {
		t.Run(entry.name, func(t *testing.T) {
			source := raw
			if entry.format != "raw" {
				source = filepath.Join(dir, entry.name+"."+entry.format)
				args := []string{"convert", "-f", "raw", "-O", entry.driver}
				if entry.options != "" {
					args = append(args, "-o", entry.options)
				}
				qemu(t, append(args, raw, source)...)
			}
			original, err := os.ReadFile(source)
			if err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(dir, "converted-"+entry.name+".qcow2")
			result, err := ConvertDisk(t.Context(), source, entry.format, target)
			if err != nil || result != (DiskConversion{SourceFormat: entry.format, Format: "qcow2", VirtualBytes: capacity}) {
				t.Fatalf("conversion: %+v, %v", result, err)
			}
			qemu(t, "compare", "-f", "raw", "-F", "qcow2", raw, target)
			qemu(t, "check", "-f", "qcow2", target)
			if _, err := ConvertDisk(t.Context(), source, entry.format, target); !errors.Is(err, os.ErrExist) {
				t.Fatalf("wanted an existing destination refusal, got %v", err)
			}
			after, err := os.ReadFile(source)
			if err != nil || !bytes.Equal(original, after) {
				t.Fatalf("source image changed: %v", err)
			}
		})
	}
	t.Run("dependency cannot be flattened accidentally", func(t *testing.T) {
		source := filepath.Join(dir, "overlay.qcow2")
		qemu(t, "create", "-f", "qcow2", "-F", "raw", "-b", raw, source)
		target := filepath.Join(dir, "refused.qcow2")
		if _, err := ConvertDisk(t.Context(), source, "qcow2", target); err == nil {
			t.Fatal("source with an external backing file was accepted")
		}
		if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("conversion published a refused disk: %v", err)
		}
	})
}
