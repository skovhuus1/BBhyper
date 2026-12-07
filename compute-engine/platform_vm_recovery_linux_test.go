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

	"filippo.io/age"
	"virtualization-platform/backup-engine"
	"virtualization-platform/storage-engine"
)

const archivedVMCompute = "/usr/lib/bbhyper/bbhyper-compute"

func TestNativeRegisterArchivedZFSVM(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_ZFS_VM") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable OpenZFS host with the native VM units")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()

	execute := func(tool string, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, tool, args...).CombinedOutput()
	}
	run := func(tool string, args ...string) string {
		t.Helper()
		output, err := execute(tool, args...)
		if err != nil {
			t.Fatalf("%s %s: %v: %s", tool, args[0], err, output)
		}
		return strings.TrimSpace(string(output))
	}
	root := t.TempDir()
	vmID := NewID()
	pool := "bbh-original-" + vmID[:8]
	recoveredPool := "bbh-recovered-" + vmID[:8]
	first, second := filepath.Join(root, "first.img"), filepath.Join(root, "second.img")
	run("truncate", "-s", "3G", first, second)
	run("zpool", "create", "-o", "cachefile=none", "-m", "none", pool, "mirror", first, second)
	t.Cleanup(func() {
		for _, name := range []string{pool, recoveredPool} {
			if exec.Command("zpool", "list", "-H", "-o", "guid", name).Run() == nil {
				if output, err := exec.Command("zpool", "export", name).CombinedOutput(); err != nil {
					t.Errorf("export disposable pool %s: %v: %s", name, err, output)
				}
			}
		}
	})
	guid := run("zpool", "get", "-Hp", "-o", "value", "guid", pool)
	volume, err := storage.CreateVMVolume(ctx, vmID, guid, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	vm := Definition{Version: ZFSVolumeVersion, ID: vmID, Name: "Recovered native VM", VCPUs: 1, MemoryMiB: 192, DiskGiB: 1,
		ZFSVolume: volume.Ref, StartPolicy: VMStartPolicy{Autostart: true, DelaySeconds: 2}}
	installRecoveryBootSector(t, ctx, vm, root)
	snapshot := volume.Dataset + "@before-disk-loss"
	run("zfs", "snapshot", snapshot)
	snapshotGUID := run("zfs", "get", "-Hp", "-o", "value", "guid", snapshot)

	recoverArgs := captureArchivedVM(t, ctx, vm, root)
	run("zpool", "export", pool)
	run("zpool", "import", "-N", "-o", "readonly=on", "-o", "cachefile=none", "-d", root, guid, recoveredPool)

	unit := "bbhyper-vm@" + vmID + ".service"
	definition := filepath.Join(DefinitionsDir, vmID+".json")
	t.Cleanup(func() {
		_ = exec.Command("systemctl", "stop", unit).Run()
		_ = exec.Command("systemctl", "clean", "--what=state", unit).Run()
		if err := os.Remove(definition); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Errorf("remove disposable VM definition: %v", err)
		}
	})
	applied := append(append([]string{}, recoverArgs...), "--apply", "--source-stopped")
	checkPhase := func(args []string, stage string) {
		t.Helper()
		var result ArchivedVMRegistration
		if err := json.Unmarshal([]byte(run(archivedVMCompute, args...)), &result); err != nil || result.State != stage ||
			result.VMID != vmID || result.Volume != volume.Ref || result.SnapshotGUIDs["before-disk-loss"] != snapshotGUID {
			t.Fatalf("registration phase %s: %+v, %v", stage, result, err)
		}
	}
	checkPhase(recoverArgs, "read-only")
	if output, err := execute(archivedVMCompute, applied...); err == nil || !bytes.Contains(output, []byte("read-write")) {
		t.Fatalf("registered a VM from a read-only pool: %v: %s", err, output)
	}
	if _, err := os.Stat(definition); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read-only recovery changed the destination definition: %v", err)
	}

	run("zpool", "export", recoveredPool)
	run("zpool", "import", "-N", "-o", "cachefile=none", "-d", root, guid, recoveredPool)
	if output, err := execute(archivedVMCompute, append(append([]string{}, recoverArgs...), "--apply")...); err == nil ||
		!bytes.Contains(output, []byte("source-stopped")) {
		t.Fatalf("allowed registration before confirmation: %v: %s", err, output)
	}
	checkPhase(recoverArgs, "ready")
	checkPhase(applied, "registered")
	checkPhase(applied, "already-registered")
	recovered, err := Load(DefinitionsDir, vmID)
	vm.StartPolicy.Autostart = false
	if err != nil || recovered.Revision() != vm.Revision() || run("systemctl", "show", "-p", "ActiveState", "--value", unit) != "inactive" {
		t.Fatalf("lost settings or started the guest while registering: %+v, %v", recovered, err)
	}
	if err := Start(ctx, vmID); err != nil {
		t.Log(run("journalctl", "--no-pager", "-u", unit, "-u", "bbhyper-vm-disk.socket", "-u", "bbhyper-vm-disk@*.service"))
		t.Fatal(err)
	}
	awaitGuestSerial(t, ctx, SerialSocketPath(vmID))
	run("systemctl", "stop", unit)
	if got := run("zfs", "get", "-Hp", "-o", "value", "guid", recoveredPool+"/bbhyper-vm-"+vmID+"@before-disk-loss"); got != snapshotGUID {
		t.Fatalf("registration changed original snapshot identity: %s", got)
	}
	t.Log("BBHYPER_ARCHIVED_VM_REREGISTERED_OK")
}

func captureArchivedVM(t *testing.T, ctx context.Context, vm Definition, root string) []string {
	t.Helper()
	sourceID := NewID()
	source, agent := filepath.Join(root, "source"), filepath.Join(root, "agent")
	if err := os.Mkdir(agent, 0700); err != nil {
		t.Fatal(err)
	}
	if err := Save(filepath.Join(source, "vms"), vm); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{
		filepath.Join(source, "compute-only"): "",
		filepath.Join(source, "version"):      "BBHyper 0.1.0\n",
		filepath.Join(agent, "agent-id"):      sourceID + "\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	key, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	keyFile, archive := filepath.Join(root, "identity"), filepath.Join(root, "backup.age")
	if err := os.WriteFile(keyFile, []byte(key.String()+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	agentMount := "/etc/bbhyper-agent"
	if err := os.Mkdir(agentMount, 0755); err == nil {
		t.Cleanup(func() {
			if err := os.Remove(agentMount); err != nil {
				t.Errorf("remove disposable agent mountpoint: %v", err)
			}
		})
	} else if !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	capture, err := exec.CommandContext(ctx, "unshare", "--mount", "--propagation", "private", "bash", "-ec",
		`mount --bind "$1" /etc/bbhyper
mount --bind "$2" /etc/bbhyper-agent
shift 2
exec "$@"`, "capture-fixture", source, agent, archivedVMCompute, "metadata", "capture", "--output", archive, "--recipient", key.Recipient().String()).CombinedOutput()
	if err != nil {
		t.Fatalf("capture archived VM: %v: %s", err, capture)
	}
	var receipt backup.PlatformMetadataReceipt
	if err := json.Unmarshal([]byte(capture), &receipt); err != nil || receipt.Node != sourceID {
		t.Fatalf("capture from original node: %+v, %v", receipt, err)
	}
	return []string{"metadata", "recover-vm", "--input", archive, "--sha256", receipt.SHA256,
		"--identity-file", keyFile, "--vm", vm.ID, "--source-node", sourceID}
}

func installRecoveryBootSector(t *testing.T, ctx context.Context, vm Definition, directory string) {
	t.Helper()
	boot := filepath.Join(directory, "boot.raw")
	buildGuestBoot(t, boot)
	body, err := os.ReadFile(boot)
	if err != nil {
		t.Fatal(err)
	}
	disk, err := storage.OpenVMVolumeDevice(ctx, vm.ID, vm.ZFSVolume, vm.SystemDiskBytes())
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	if _, err := disk.WriteAt(body, 0); err != nil {
		t.Fatal(err)
	}
	if err := disk.Sync(); err != nil {
		t.Fatal(err)
	}
}
