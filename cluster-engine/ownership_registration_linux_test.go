//go:build linux

package cluster

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	clientv3 "go.etcd.io/etcd/client/v3"
	"virtualization-platform/storage-engine"
)

func testNativeVMOwnershipRegistration(t *testing.T, ctx context.Context, store *OwnershipStore,
	config OwnershipConnection, compute, definitions, poolGUID, clusterID string, node NodeBoot, bootSector []byte,
) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(hostQuorumAdminDir, 0700))
	t.Cleanup(func() { _ = os.RemoveAll(hostQuorumAdminDir) })
	for _, name := range []string{"quorum.json", "ca.pem"} {
		payload, err := os.ReadFile(filepath.Join(hostQuorumObserverDir, name))
		must(err)
		writeQuorumFixture(t, filepath.Join(hostQuorumAdminDir, name), payload)
	}
	private, err := x509.MarshalPKCS8PrivateKey(config.ClientCert.PrivateKey)
	must(err)
	defer clear(private)
	writeQuorumFixture(t, filepath.Join(hostQuorumAdminDir, "client-key.pem"),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private}))
	writeQuorumFixture(t, filepath.Join(hostQuorumAdminDir, "client.pem"),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: config.ClientCert.Certificate[0]}))

	vm := VM{ClusterID: clusterID, ID: fixtureID(1151)}
	claim := Claim{VM: vm, Owner: node, Generation: 1}
	admin, err := newQuorumClient(config)
	must(err)
	defer admin.Close()
	const role = "initial-owner-fixture-reader"
	_, err = admin.RoleAdd(ctx, role)
	must(err)
	_, err = admin.RoleGrantPermission(ctx, role, vm.key(), "", clientv3.PermissionType(clientv3.PermRead))
	must(err)
	_, err = admin.UserGrantRole(ctx, node.NodeID, role)
	must(err)
	volume, err := storage.CreateVMVolume(ctx, vm.ID, poolGUID, 1<<30)
	must(err)
	disk, err := storage.OpenVMVolumeDevice(ctx, vm.ID, volume.Ref, 1<<30)
	must(err)
	_, err = disk.WriteAt(bootSector, 0)
	must(errors.Join(err, disk.Sync(), disk.Close()))
	definition := filepath.Join(definitions, vm.ID+".json")
	unit := "bbhyper-vm@" + vm.ID + ".service"
	t.Cleanup(func() {
		_ = exec.Command("systemctl", "stop", unit).Run()
		_ = os.Remove(definition)
	})
	machine := map[string]any{"version": 2, "id": vm.ID, "name": "First cluster owner fixture",
		"vcpus": 1, "memoryMiB": 128, "diskGiB": 1, "zfsVolume": volume.Ref}
	writeQuorumFixture(t, definition, quorumFixtureJSON(t, machine))
	command := func(name string, args ...string) ([]byte, error) {
		t.Helper()
		return exec.CommandContext(ctx, name, args...).CombinedOutput()
	}
	output, err := command(compute, "definition-revision", vm.ID)
	if err != nil {
		t.Fatalf("read the standalone ZFS definition revision: %v\n%s", err, output)
	}
	revision := strings.TrimSpace(string(output))
	register := func(revision string) ([]byte, error) {
		t.Helper()
		return command(compute, "vm-ownership-register", "--vm", vm.ID, "--cluster", vm.ClusterID, "--revision", revision)
	}
	if out, err := register(strings.Repeat("a", 64)); err == nil {
		t.Fatalf("registered a stale definition: %s", out)
	}
	if _, err := store.Observe(ctx, vm); !errors.Is(err, ErrOwnershipMissing) {
		t.Fatalf("failed registration left an owner: %v", err)
	}
	// Simulate a reboot after the local definition was protected but before
	// quorum recorded the first owner.
	previousBoot := claim
	previousBoot.Owner.BootID = fixtureID(1153)
	machine["version"] = 3
	machine["ownership"] = previousBoot
	must(os.Remove(definition))
	writeQuorumFixture(t, definition, quorumFixtureJSON(t, machine))
	registered, err := register(revision)
	if err != nil {
		t.Fatalf("register VM ownership: %v\n%s", err, registered)
	}
	var result Claim
	if err := json.Unmarshal(registered, &result); err != nil || result != claim {
		t.Fatalf("unexpected owner: %s, %v", registered, err)
	}
	must(store.Authorize(ctx, claim))
	if replay, err := register(revision); err != nil || !bytes.Equal(registered, replay) {
		t.Fatalf("retry changed the registration: %v\n%s", err, replay)
	}
	if out, err := command("systemctl", "start", unit); err != nil {
		t.Fatalf("the registered VM could not start through systemd: %v\n%s", err, out)
	}
	awaitNativeFailoverGuest(t, ctx, vm.ID)
	if out, err := register(revision); err == nil {
		t.Fatalf("registration accepted a running VM: %s", out)
	}
	if out, err := command("systemctl", "stop", unit); err != nil {
		t.Fatalf("stop the test VM: %v\n%s", err, out)
	}

	key := hostPresenceKey(clusterID, node.NodeID)
	current, err := admin.Get(ctx, key)
	must(err)
	if len(current.Kvs) != 1 {
		t.Fatal("the test host did not publish its current boot")
	}
	lease := clientv3.WithLease(clientv3.LeaseID(current.Kvs[0].Lease))
	restore := func() {
		_, err := admin.Put(ctx, key, string(current.Kvs[0].Value), lease)
		must(err)
	}
	defer restore()
	other := claim
	other.VM.ID = fixtureID(1152)
	stop := errors.New("definition was not persisted")
	if err := store.registerInitialOwner(ctx, other, nil, func() error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("registration accepted a failed protection step: %v", err)
	}
	if _, err := store.Observe(ctx, other.VM); !errors.Is(err, ErrOwnershipMissing) {
		t.Fatalf("the first owner was published before the definition was protected: %v", err)
	}
	rotated := node
	rotated.BootID = fixtureID(1154)
	err = store.registerInitialOwner(ctx, other, nil, func() error {
		_, err := admin.Put(ctx, key, string(quorumFixtureJSON(t, rotated)), lease)
		return err
	})
	if !errors.Is(err, ErrLiveMigrationSourceBootUnconfirmed) {
		t.Fatalf("registration accepted a changed boot after local protection: %v", err)
	}
	if _, err := store.Observe(ctx, other.VM); !errors.Is(err, ErrOwnershipMissing) {
		t.Fatalf("the changed heartbeat published an owner: %v", err)
	}
	restore()
	existing, err := store.Bootstrap(ctx, other.VM, previousBoot.Owner)
	must(err)
	if err := store.registerInitialOwner(ctx, other, nil, func() error {
		t.Fatal("registration tried to replace an established owner")
		return nil
	}); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("an existing owner was accepted as a first registration: %v", err)
	}
	must(store.Authorize(ctx, existing))
}
