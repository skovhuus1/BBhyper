//go:build linux

package cluster

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"virtualization-platform/storage-engine"
)

func TestNativeClusterVMFailover(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_ZFS_FAILOVER") != "1" {
		t.Skip("requires a disposable systemd host with etcd, BBHyper, OpenZFS and QEMU")
	}
	etcd, compute := os.Getenv("BBHYPER_TEST_ETCD_BINARY"), os.Getenv("BBHYPER_TEST_CLUSTER_COMPUTE")
	if os.Geteuid() != 0 || !filepath.IsAbs(etcd) || !filepath.IsAbs(compute) {
		t.Fatal("failover test requires root and absolute paths to etcd and BBHyper Compute")
	}
	const (
		definitions = "/etc/bbhyper/vms"
		identity    = "/etc/bbhyper-agent"
		ownership   = "/etc/bbhyper/ownership"
	)
	for _, directory := range []string{identity, ownership} {
		if _, err := os.Lstat(directory); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the failover fixture requires an unused directory %s: %v", directory, err)
		}
	}
	store, _, _, authority, _ := newOwnershipTestCluster(t, etcd)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	defer cancel()
	run := func(name string, args ...string) []byte {
		t.Helper()
		out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return out
	}
	vm := VM{ClusterID: fixtureID(1), ID: fixtureID(72)}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		t.Fatal(err)
	}
	source := NodeBoot{NodeID: fixtureID(73), BootID: fixtureID(74)}
	destination := NodeBoot{NodeID: fixtureID(75), BootID: strings.TrimSpace(string(boot))}
	previous, err := store.Bootstrap(ctx, vm, source)
	if err != nil {
		t.Fatal(err)
	}
	for _, directory := range []string{identity, ownership} {
		if err := os.Mkdir(directory, 0700); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(directory) })
	}
	writeQuorumFixture(t, identity+"/agent-id", []byte(destination.NodeID+"\n"))
	for _, name := range []string{"quorum.json", "ca.pem", "client.pem", "client-key.pem"} {
		value, err := os.ReadFile(filepath.Join(authority, name))
		if err != nil {
			t.Fatal(err)
		}
		writeQuorumFixture(t, filepath.Join(ownership, name), value)
		clear(value)
	}

	files := t.TempDir()
	pool := fmt.Sprintf("bbh-failover-%d", os.Getpid())
	left, right := filepath.Join(files, "left"), filepath.Join(files, "right")
	run("truncate", "-s", "4G", left, right)
	run("zpool", "create", "-o", "cachefile=none", "-m", "none", pool, "mirror", left, right)
	t.Cleanup(func() {
		if output, err := exec.Command("zpool", "destroy", pool).CombinedOutput(); err != nil {
			t.Errorf("destroy disposable failover pool: %v: %s", err, output)
		}
	})
	guid := strings.TrimSpace(string(run("zpool", "get", "-Hp", "-o", "value", "guid", pool)))
	volume, err := storage.CreateVMVolume(ctx, vm.ID, guid, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	object, sector := filepath.Join(files, "serial.o"), filepath.Join(files, "serial.raw")
	run("as", "--32", "-o", object, "../compute-engine/testdata/serial-boot.S")
	run("objcopy", "-O", "binary", "-j", ".text", object, sector)
	bootSector, err := os.ReadFile(sector)
	if err != nil {
		t.Fatal(err)
	}
	dev, err := storage.OpenVMVolumeDevice(ctx, vm.ID, volume.Ref, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	_, ioErr := dev.WriteAt(bootSector, 0)
	if err := errors.Join(ioErr, dev.Sync(), dev.Close()); err != nil {
		t.Fatal(err)
	}
	definition := filepath.Join(definitions, vm.ID+".json")
	if _, err := os.Lstat(definition); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the fixture definition already exists: %v", err)
	}
	unit := "bbhyper-vm@" + vm.ID + ".service"
	t.Cleanup(func() {
		_ = exec.Command("systemctl", "stop", unit).Run()
		_ = exec.Command("systemctl", "clean", "--what=state", unit).Run()
		_ = os.Remove(definition)
	})
	writeQuorumFixture(t, definition, quorumFixtureJSON(t, map[string]any{
		"version": 3, "id": vm.ID, "name": "Fenced ZFS takeover", "vcpus": 1,
		"memoryMiB": 128, "diskGiB": 1, "zfsVolume": volume.Ref, "ownership": previous,
	}))
	revision := func() string {
		t.Helper()
		return strings.TrimSpace(string(run(compute, "definition-revision", vm.ID)))
	}
	before := revision()
	handoff := Handoff{ID: fixtureID(76), Previous: previous, Destination: destination}
	args := []string{"vm-ownership-activate", "--vm", vm.ID, "--cluster", vm.ClusterID, "--handoff", handoff.ID, "--previous-revision"}
	reject := func(want string, rev string) {
		t.Helper()
		out, err := exec.CommandContext(ctx, compute, append(args, rev)...).CombinedOutput()
		if err == nil || !strings.Contains(string(out), want) || revision() != before {
			t.Fatalf("expected %q and an unchanged definition: %v\n%s", want, err, out)
		}
		if pid := strings.TrimSpace(string(run("systemctl", "show", "-p", "MainPID", "--value", unit))); pid != "0" {
			t.Fatalf("the rejected activation started the VM: PID %s", pid)
		}
	}
	reject(ErrFencingUnconfirmed.Error(), before)
	_, err = store.Transfer(ctx, handoff, testFencer(func(context.Context, Handoff) (FenceProof, error) {
		return FenceProof{}, errors.New("fixture source still active")
	}))
	if !errors.Is(err, ErrFencingUnconfirmed) {
		t.Fatalf("expected pending fencing: %v", err)
	}
	reject(ErrOwnershipInHandoff.Error(), before)
	claim, err := store.Transfer(ctx, handoff, testFencer(func(_ context.Context, move Handoff) (FenceProof, error) {
		return FenceProof{Handoff: move, Evidence: "fixture confirmed the former writer was isolated"}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	reject("does not match the recorded source revision", strings.Repeat("0", 64))
	run("zfs", "set", "readonly=on", volume.Dataset)
	reject("requires the original verified writable OpenZFS volume", before)
	run("zfs", "set", "readonly=off", volume.Dataset)
	activate := func() {
		t.Helper()
		var result struct {
			HandoffID string
			Ownership Claim
			Revision  string
			State     string
		}
		if err := json.Unmarshal(run(compute, append(args, before)...), &result); err != nil ||
			result.HandoffID != handoff.ID || result.Ownership != claim || result.State != "running" || result.Revision != revision() {
			t.Fatalf("unexpected failover result %+v: %v", result, err)
		}
	}
	activate()
	pid := string(run("systemctl", "show", "-p", "MainPID", "--value", unit))
	activate()
	if replay := string(run("systemctl", "show", "-p", "MainPID", "--value", unit)); pid == "0\n" || pid != replay {
		t.Fatalf("retry restarted or failed to start the VM: %s -> %s", pid, replay)
	}
	serial, err := (&net.Dialer{}).DialContext(ctx, "unix", "/run/bbhyper-guest-"+vm.ID+"/serial.sock")
	if err != nil {
		t.Fatal(err)
	}
	defer serial.Close()
	if err := serial.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(io.LimitReader(serial, 8192))
	for {
		frame, err := reader.ReadString('!')
		if err != nil {
			t.Fatalf("the original disk did not boot: %v", err)
		}
		if frame == "BBH!" {
			break
		}
	}
	if err := AuthorizeNodeClaim(ctx, ownership, source, previous); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("the source claim regained write access: %v", err)
	}
}
