//go:build linux

package compute

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestNativeRecoveryQCOW2Analysis(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_RECOVERY_DISKS") != "1" {
		t.Skip("requires qemu-img and Bubblewrap on a disposable Linux node")
	}
	definitions, state, runtime := t.TempDir(), t.TempDir(), t.TempDir()
	run := func(arguments ...string) {
		t.Helper()
		if out, err := exec.CommandContext(t.Context(), imageTool, arguments...).CombinedOutput(); err != nil {
			t.Fatalf("qemu-img %v: %v: %s", arguments, err, out)
		}
	}
	create := func(arguments ...string) (RecoveryDiskAnalysisRequest, string) {
		t.Helper()
		vm := NewID()
		dir := filepath.Join(state, recoveryStateDirectoryPrefix+vm)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "disk.qcow2")
		run(append(append([]string{"create", "-f", "qcow2"}, arguments...), path, "8M")...)
		return RecoveryDiskAnalysisRequest{VMID: vm, Revision: recoveryTestRevision(t, path)}, path
	}
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	inspect := func(source RecoveryDiskAnalysisRequest) RecoveryDiskAnalysis {
		t.Helper()
		report, err := inspectRecoveryQCOW2At(t.Context(), source, definitions, state, runtime)
		if err != nil || !report.ValidFor(source) {
			t.Fatalf("analysis failed: %+v %v", report, err)
		}
		return report
	}

	healthy, healthyPath := create()
	raw := filepath.Join(t.TempDir(), "gpt.raw")
	if err := os.WriteFile(raw, recoveryTestGPT(512, 8<<20), 0600); err != nil {
		t.Fatal(err)
	}
	run("convert", "-f", "raw", "-O", "qcow2", raw, healthyPath)
	healthy.Revision = recoveryTestRevision(t, healthyPath)
	if os.Geteuid() == 0 {
		if err := os.Chmod(healthyPath, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(healthyPath, 65534, 65534); err != nil {
			t.Fatal(err)
		}
		healthy.Revision = recoveryTestRevision(t, healthyPath)
	}
	snapshot := read(healthyPath)
	report := inspect(healthy)
	if report.Header != "standalone" || report.Check != "consistent" || report.VirtualBytes != 8<<20 {
		file, info, err := openRecoveryAnalysisSource(t.Context(), healthy, definitions, state, runtime)
		if err != nil {
			t.Fatalf("cannot reopen the disposable image: %v", err)
		}
		view, err := openReadOnlyDiskView(t.Context(), openDiskImport{file: file, info: info}, "raw", "")
		file.Close()
		if err != nil {
			t.Fatalf("standalone disk did not pass the read-only check: %+v. Cannot start the test export: %v", report, err)
		}
		defer view.Close()
		sandbox, source := recoveryAnalysisDisk(view)
		output, err := sandbox.command(t.Context(), nil, imageTool, "check", "--output=json", "-f", "qcow2", source).CombinedOutput()
		t.Fatalf("standalone disk did not pass the read-only check: %+v. QEMU: %v: %s", report, err, output)
	}
	if report.Partitions == nil || report.Partitions.Scheme != "gpt" ||
		report.Partitions.State != "readable" || len(report.Partitions.Partitions) != 1 ||
		report.Partitions.Partitions[0].Name != "EFI" {
		t.Fatalf("the read-only QEMU export did not expose the real GPT: %+v", report.Partitions)
	}
	file, info, err := openRecoveryAnalysisSource(t.Context(), healthy, definitions, state, runtime)
	if err != nil {
		t.Fatal(err)
	}
	view, err := openReadOnlyDiskView(t.Context(), openDiskImport{file: file, info: info}, "raw", "")
	file.Close()
	if err != nil {
		t.Fatal(err)
	}
	sandbox, source := recoveryAnalysisDisk(view)
	if _, err := sandbox.image(t.Context(), nil, "info", "--output=json", "-f", "qcow2", source); err != nil {
		view.Close()
		t.Fatalf("cannot read the exported image: %v", err)
	}
	write := sandbox.command(t.Context(), nil, "/usr/bin/qemu-io", "-f", "raw", "-c", "write -P 0 0 512", source)
	output, err := write.CombinedOutput()
	view.Close()
	if err == nil {
		t.Fatalf("the raw export accepted a write: %s", output)
	}
	if !bytes.Equal(snapshot, read(healthyPath)) || healthy.Revision != recoveryTestRevision(t, healthyPath) {
		t.Fatal("the metadata check changed the source image")
	}

	linked, linkedPath := create("-u", "-F", "qcow2", "-b", "../../missing-base.qcow2")
	linkSnapshot := read(linkedPath)
	if report := inspect(linked); report.Header != "requires-backing" || report.Check != "not-run" || report.BackingName != "missing-base.qcow2" {
		t.Fatalf("missing backing image was not identified: %+v", report)
	}
	if !bytes.Equal(linkSnapshot, read(linkedPath)) {
		t.Fatal("the backing analysis changed the source image")
	}

	truncated, truncatedPath := create()
	if err := os.Truncate(truncatedPath, 20); err != nil {
		t.Fatal(err)
	}
	if _, err := inspectRecoveryQCOW2At(t.Context(), truncated, definitions, state, runtime); !errors.Is(err, ErrImportChanged) {
		t.Fatalf("expected stale revision error, got %v", err)
	}
	truncated.Revision = recoveryTestRevision(t, truncatedPath)
	if report := inspect(truncated); report.Header != "invalid" || report.Check != "not-run" {
		t.Fatalf("invalid header was not reported: %+v", report)
	}
	if err := os.Mkdir(filepath.Join(runtime, recoveryStateDirectoryPrefix+healthy.VMID), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := inspectRecoveryQCOW2At(t.Context(), healthy, definitions, state, runtime); !errors.Is(err, ErrImportChanged) {
		t.Fatalf("the running guest was accepted: %v", err)
	}
	if err := os.Remove(linkedPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(healthyPath, linkedPath); err != nil {
		t.Fatal(err)
	}
	if _, err := inspectRecoveryQCOW2At(t.Context(), linked, definitions, state, runtime); !errors.Is(err, ErrRecoverySourceMissing) {
		t.Fatalf("symlink was accepted: %v", err)
	}
	t.Log("BBHYPER_RECOVERY_QCOW2_ANALYSIS_OK")
}

func recoveryTestRevision(t *testing.T, path string) string {
	t.Helper()
	var stat unix.Stat_t
	if err := unix.Lstat(path, &stat); err != nil {
		t.Fatal(err)
	}
	return importDiskRevision(stat)
}

func TestRecoveryBackingDisplayName(t *testing.T) {
	for input, expected := range map[string]string{
		"/archive/base.qcow2":          "base.qcow2",
		"C:\\archive\\base.qcow2":      "",
		"../base.qcow2":                "base.qcow2",
		"nbd://controller/private.img": "",
		"\x00base.qcow2":               "",
		"test\u202eqcow2":              "",
	} {
		if actual := recoveryBackingDisplayName(input); actual != expected {
			t.Errorf("recoveryBackingDisplayName(%q) = %q, want %q", input, actual, expected)
		}
	}
}
