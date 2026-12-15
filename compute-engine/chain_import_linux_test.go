package compute

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestNativeQCOWChain(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_DISK_IMPORT") != "1" {
		t.Skip("requires qemu-img and bubblewrap")
	}
	dir := t.TempDir()
	run := func(tool string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), tool, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s %v", args, out, err)
		}
	}
	names := []string{"base.qcow2", "mid.qcow2", "top.qcow2"}
	original := map[string][]byte{}
	for i, name := range names {
		if i == 0 {
			run(imageTool, "create", "-f", "qcow2", name, "8M")
		} else {
			run(imageTool, "create", "-f", "qcow2", "-F", "qcow2", "-b", names[i-1], name)
		}
		run("/usr/bin/qemu-io", "-f", "qcow2", "-c", fmt.Sprintf("write -P %d %dM 64k", i+31, i), name)
	}
	for _, name := range names {
		path := filepath.Join(dir, name)
		if err := os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		original[path] = data
	}
	base, mid, top := filepath.Join(dir, names[0]), filepath.Join(dir, names[1]), filepath.Join(dir, names[2])
	dst := filepath.Join(dir, "flattened.qcow2")
	for _, bad := range [][]string{{base}, {mid}, {mid, mid}, {base, mid}, {mid, top}, {mid, base, top}} {
		if _, err := ConvertQCOWChain(t.Context(), top, bad, dst); err == nil {
			t.Fatal("invalid chain accepted", bad)
		}
		if _, err := os.Lstat(dst); !os.IsNotExist(err) {
			t.Fatal("published refused chain")
		}
	}
	if _, err := ConvertQCOWChain(t.Context(), top, []string{mid, base}, dst); err != nil {
		t.Fatal(err)
	}
	run(imageTool, "compare", "-f", "qcow2", "-F", "qcow2", top, dst)
	for path, want := range original {
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("source changed %s: %v", path, err)
		}
		if err := os.Rename(path, path+".offline"); err != nil {
			t.Fatal(err)
		}
	}
	run(imageTool, "check", "-f", "qcow2", dst)
	for i := range names {
		run("/usr/bin/qemu-io", "-r", "-f", "qcow2", "-c", fmt.Sprintf("read -P %d %dM 64k", i+31, i), dst)
	}
}
