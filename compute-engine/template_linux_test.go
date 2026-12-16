package compute

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"virtualization-platform/network-engine"
)

func TestNativeTemplates(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_CPU_POLICY") != "1" {
		t.Skip("requires qemu-img and root")
	}
	ctx := t.Context()
	s := templateStore{t.TempDir(), t.TempDir(), os.Getgid()}
	id := NewID()
	src := filepath.Join(s.root, "source")
	if err := os.WriteFile(src, []byte("guest marker"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(src, 1<<30); err != nil {
		t.Fatal(err)
	}
	if err := s.create(ctx, id, src); err != nil {
		t.Fatal(err)
	}
	rows, err := s.deploy(ctx, id, []Deployment{{"full", false, 1, 512, 1}, {"linked", true, 1, 512, 1}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].ID == rows[1].ID || network.MAC(rows[0].ID) == network.MAC(rows[1].ID) {
		t.Fatal("identity reused")
	}
	for _, d := range rows {
		path := filepath.Join(s.root, "bbhyper-guest-"+d.ID, "disk.qcow2")
		if out, e := exec.CommandContext(ctx, imageTool, "compare", "-f", "raw", "-F", "qcow2", src, path).CombinedOutput(); e != nil {
			t.Fatalf("%v %s", e, out)
		}
		out, e := exec.CommandContext(ctx, imageTool, "info", path).CombinedOutput()
		if e != nil || strings.Contains(string(out), "backing file:") != (d.LinkedTemplate != "") {
			t.Fatalf("bad backing %s", out)
		}
	}
	if err = s.remove(id); err == nil {
		t.Fatal("deleted dependency")
	}
	if err = os.Remove(filepath.Join(s.definitions, rows[1].ID+".json")); err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(filepath.Join(s.root, "private", "bbhyper-guest-"+rows[1].ID)); err != nil {
		t.Fatal(err)
	}
	if err = s.remove(id); err != nil {
		t.Fatal(err)
	}
	if err = exec.CommandContext(ctx, imageTool, "check", filepath.Join(s.root, "bbhyper-guest-"+rows[0].ID, "disk.qcow2")).Run(); err != nil {
		t.Fatal(err)
	}
}
