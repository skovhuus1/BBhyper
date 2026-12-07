//go:build linux

package compute

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeRegisterArchivedQCOW2VM(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_ARCHIVED_QCOW2") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable Linux host with loop-backed ext4 and the native VM units")
	}
	for _, filesystem := range []string{"ext4", "xfs"} {
		t.Run(filesystem, func(t *testing.T) { testArchivedQCOW2Registration(t, filesystem) })
	}
}

func testArchivedQCOW2Registration(t *testing.T, filesystemType string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	run := func(tool string, args ...string) string {
		t.Helper()
		output, err := exec.CommandContext(ctx, tool, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %s: %v: %s", tool, args[0], err, output)
		}
		return strings.TrimSpace(string(output))
	}
	base := t.TempDir()
	vmID := NewID()
	vm := Definition{Version: Version, ID: vmID, Name: "Recovered QCOW2 VM", VCPUs: 1, MemoryMiB: 192, DiskGiB: 1,
		StartPolicy: VMStartPolicy{Autostart: true, DelaySeconds: 2}}
	state := filepath.Join("/var/lib/private", "bbhyper-guest-"+vmID)
	unit := "bbhyper-vm@" + vmID + ".service"
	definition := filepath.Join(DefinitionsDir, vmID+".json")
	if err := os.MkdirAll(filepath.Dir(state), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = exec.Command("systemctl", "stop", unit).Run()
		_ = exec.Command("umount", state).Run()
		_ = exec.Command("systemctl", "clean", "--what=state", unit).Run()
		_ = os.Remove(state)
		if err := os.Remove(definition); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Errorf("remove the disposable VM definition: %v", err)
		}
	})
	filesystem := filepath.Join(base, "vm-storage.img")
	run("truncate", "-s", "512M", filesystem)
	if filesystemType == "ext4" {
		run("mkfs.ext4", "-F", filesystem)
	} else {
		run("mkfs.xfs", "-f", filesystem)
	}
	run("mount", "-o", "loop", filesystem, state)

	boot := filepath.Join(base, "boot.raw")
	buildGuestBoot(t, boot)
	run("truncate", "-s", "1G", boot)
	disk := filepath.Join(state, "disk.qcow2")
	run(imageTool, "convert", "-f", "raw", "-O", "qcow2", boot, disk)
	snapshot := "bbh-" + NewID()
	run(imageTool, "snapshot", "-c", snapshot, disk)
	recoverArgs := captureArchivedVM(t, ctx, vm, base)

	// A guest may write additional data after the platform backup. The
	// same original disk remains valid, while a copy at the same path does not.
	run("qemu-io", "-f", "qcow2", "-c", "write -P 23 1048576 4096", disk)
	original := disk + ".original"
	run("mv", disk, original)
	run("cp", "--sparse=always", original, disk)
	if output, err := exec.CommandContext(ctx, archivedVMCompute, recoverArgs...).CombinedOutput(); err == nil ||
		!bytes.Contains(output, []byte("not the original file")) {
		t.Fatalf("accepted a replacement disk at the original path: %v: %s", err, output)
	}
	run("rm", disk)
	run("mv", original, disk)
	check := func(args []string, stage string) {
		t.Helper()
		var result ArchivedVMRegistration
		if err := json.Unmarshal([]byte(run(archivedVMCompute, args...)), &result); err != nil ||
			result.State != stage || result.VMID != vmID || !ValidMediaDigest(result.LocalDiskIdentity) ||
			result.ManagedSnapshots[snapshot] == "" {
			t.Fatalf("registration phase %s: %+v, %v", stage, result, err)
		}
	}

	run("umount", state)
	run("mount", "-o", "loop,ro", filesystem, state)
	check(recoverArgs, "read-only")
	applied := append(append([]string{}, recoverArgs...), "--apply", "--source-stopped")
	if output, err := exec.CommandContext(ctx, archivedVMCompute, applied...).CombinedOutput(); err == nil ||
		!bytes.Contains(output, []byte("read-write")) {
		t.Fatalf("registered a VM from a read-only filesystem: %v: %s", err, output)
	}
	if _, err := os.Stat(definition); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read-only recovery changed the destination definition: %v", err)
	}

	run("umount", state)
	run("mount", "-o", "loop", filesystem, state)
	check(applied, "registered")
	check(applied, "already-registered")
	recovered, err := Load(DefinitionsDir, vmID)
	vm.StartPolicy.Autostart = false
	if err != nil || recovered.Revision() != vm.Revision() || run("systemctl", "show", "-p", "ActiveState", "--value", unit) != "inactive" {
		t.Fatalf("lost settings or started the guest while registering: %+v, %v", recovered, err)
	}
	if err := Start(ctx, vmID); err != nil {
		t.Log(run("journalctl", "--no-pager", "-u", unit))
		t.Fatal(err)
	}
	awaitGuestSerial(t, ctx, SerialSocketPath(vmID))
	run("systemctl", "stop", unit)
	run("qemu-io", "-f", "qcow2", "-c", "read -P 23 1048576 4096", disk)
	t.Log("BBHYPER_ARCHIVED_QCOW2_VM_REREGISTERED_OK")
}
