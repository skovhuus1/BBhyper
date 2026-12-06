//go:build linux

package cluster

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"virtualization-platform/storage-engine"
)

func testNativeLiveMigrationDiskReceiver(t *testing.T, ctx context.Context, store *OwnershipStore, config OwnershipConnection,
	compute, definitions, pool, poolGUID string, probe Claim, probeRevision string,
) {
	run := func(name string, input any, args ...string) ([]byte, error) {
		t.Helper()
		command := exec.CommandContext(ctx, name, args...)
		if input != nil {
			command.Stdin = bytes.NewReader(quorumFixtureJSON(t, input))
		}
		return command.CombinedOutput()
	}
	must := func(name string, input any, args ...string) []byte {
		t.Helper()
		out, err := run(name, input, args...)
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return out
	}
	decode := func(data []byte, target any) {
		t.Helper()
		if err := json.Unmarshal(data, target); err != nil {
			t.Fatalf("decode migration reply: %v\n%s", err, data)
		}
	}
	remote := NodeBoot{NodeID: fixtureID(1123), BootID: fixtureID(1124)}
	inspection := Handoff{ID: fixtureID(1122), Previous: probe, Destination: remote, LiveMigration: true}
	vm := VM{ClusterID: probe.VM.ClusterID, ID: fixtureID(1125)}
	owner, err := store.Bootstrap(ctx, vm, remote)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := newQuorumClient(config)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	move := Handoff{ID: fixtureID(1126), Previous: owner, Destination: probe.Owner, LiveMigration: true}
	// Extend the HA test observer only to the records read by the two migration probes.
	const role = "live-receiver-fixture-reader"
	if _, err := admin.RoleAdd(ctx, role); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{vm.key(), inspection.liveMigrationKey(), move.liveMigrationKey()} {
		if _, err := admin.RoleGrantPermission(ctx, role, key, "", clientv3.PermissionType(clientv3.PermRead)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := admin.UserGrantRole(ctx, probe.Owner.NodeID, role); err != nil {
		t.Fatal(err)
	}
	var source struct {
		CPU json.RawMessage `json:"cpu"`
	}
	decode(must(compute, map[string]any{"handoff": inspection, "definitionRevision": probeRevision},
		"vm-live-migration-inspect-source"), &source)
	if len(source.CPU) == 0 {
		t.Fatal("the running probe did not report its KVM CPU profile")
	}

	publishTestLiveMigrationPresence(t, ctx, admin, vm.ClusterID, remote)
	// The approved HA fixture already publishes the local boot. Reuse its
	// exact identity and heartbeat for this separate live migration.
	definition := filepath.Join(definitions, vm.ID+".json")
	unit := "bbhyper-vm@" + vm.ID + ".service"
	t.Cleanup(func() {
		_ = exec.Command("systemctl", "stop", unit).Run()
		_ = exec.Command("systemctl", "clean", "--what=state", unit).Run()
		for _, path := range []string{definition, filepath.Join(definitions, ".migration-incoming-"+vm.ID+".json"),
			filepath.Join(definitions, ".migration-disk-"+vm.ID+".json")} {
			_ = os.Remove(path)
		}
	})
	// The source zvol deliberately does not exist on this host.
	machine := map[string]any{"version": 3, "id": vm.ID, "name": "Incoming disk fixture", "vcpus": 1,
		"memoryMiB": 128, "diskGiB": 1, "ownership": owner, "zfsVolume": map[string]string{"poolGuid": "1", "volumeGuid": "2"}}
	if _, err := os.Stat(definition); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fixture definition already exists: %v", err)
	}
	writeQuorumFixture(t, definition, quorumFixtureJSON(t, machine))
	revision := strings.TrimSpace(string(must(compute, nil, "definition-revision", vm.ID)))
	if err := os.Remove(definition); err != nil {
		t.Fatal(err)
	}
	prepare := map[string]any{"handoff": move, "definitionRevision": revision}
	target := map[string]any{"preparation": prepare, "definition": machine, "cpu": source.CPU}
	diskTarget := map[string]any{"target": target, "poolGuid": poolGUID, "constraints": map[string]string{"media": "any"}}
	must(compute, diskTarget, "vm-live-migration-inspect-disk-destination")
	if current, err := store.Observe(ctx, vm); err != nil || current.Claim != owner || current.Pending != nil {
		t.Fatalf("inspection changed the source write owner or reserved the move: %+v, %v", current, err)
	}
	staging := pool + "/bbhyper-incoming-" + move.ID
	if out, err := run("zfs", nil, "list", staging); err == nil {
		t.Fatalf("inspection created an incoming volume: %s", out)
	}
	if err := store.ReserveLiveMigration(ctx, move); err != nil {
		t.Fatal(err)
	}
	var reserved struct {
		Destination storage.VMVolumeRef `json:"destination"`
	}
	reservation := must(compute, diskTarget, "vm-live-migration-reserve-disk")
	decode(reservation, &reserved)
	if reserved.Destination.PoolGUID != poolGUID || !reserved.Destination.Valid() {
		t.Fatalf("unexpected receiver volume: %+v", reserved)
	}
	target["disk"] = json.RawMessage(reservation)
	prepared, err := run(compute, target, "vm-live-migration-prepare")
	if err != nil {
		out, _ := run("journalctl", nil, "--no-pager", "-u", unit, "-u", "bbhyper-vm-disk@*.service")
		t.Fatalf("prepare isolated-disk receiver: %v\n%s\n%s", err, prepared, out)
	}
	if replay := must(compute, target, "vm-live-migration-prepare"); !bytes.Equal(replay, prepared) {
		t.Fatalf("retry changed the paused receiver: %s vs %s", prepared, replay)
	}
	var state struct {
		Status  string `json:"status"`
		Running bool   `json:"running"`
	}
	decode(must(compute, nil, "status", vm.ID), &state)
	if state.Status != "inmigrate" || state.Running {
		t.Fatalf("the destination did not wait for live migration: %+v", state)
	}
	if got := strings.TrimSpace(string(must(compute, nil, "definition-revision", vm.ID))); got != revision {
		t.Fatalf("preparation changed the source revision: %s", got)
	}
	testNativeReceiverDiskFD(t, ctx, vm.ID, reserved.Destination.VolumeGUID)
	if out, err := run(compute, json.RawMessage(prepared), "vm-live-migration-activate"); err == nil {
		t.Fatalf("an empty disk was eligible for activation: %s", out)
	}
	if current, err := store.Observe(ctx, vm); err != nil || current.Claim != owner || current.Pending == nil || *current.Pending != move {
		t.Fatalf("preparation changed the source write owner: %+v, %v", current, err)
	}
	if err := store.BeginLiveMigrationCancellation(ctx, move); err != nil {
		t.Fatal(err)
	}
	if err := store.CancelLiveMigration(ctx, move, func(context.Context, Handoff) error {
		// The disposable source boot has no running instance in this fixture.
		return nil
	}, func(context.Context, Handoff) error {
		out, err := run(compute, prepare, "vm-live-migration-discard")
		if err != nil {
			t.Fatalf("discard isolated-disk receiver: %v\n%s", err, out)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(definition); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("discard retained the receiver definition: %v", err)
	}
	if out, err := run("zfs", nil, "list", staging); err == nil {
		t.Fatalf("discard retained the isolated receiver volume: %s", out)
	}
	if err := store.Authorize(ctx, owner); err != nil {
		t.Fatalf("cancellation did not restore the source admission: %v", err)
	}
}

func testNativeReceiverDiskFD(t *testing.T, ctx context.Context, vmID, expectedGUID string) {
	t.Helper()
	connection, err := (&net.Dialer{}).DialContext(ctx, "unix", "/run/bbhyper-guest-"+vmID+"/qmp.sock")
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if err := connection.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	reader, writer := json.NewDecoder(connection), json.NewEncoder(connection)
	var greeting json.RawMessage
	if err := reader.Decode(&greeting); err != nil {
		t.Fatal(err)
	}
	call := func(command string, result any) {
		t.Helper()
		if err := writer.Encode(map[string]string{"execute": command, "id": command}); err != nil {
			t.Fatal(err)
		}
		for {
			var response struct {
				ID     string          `json:"id"`
				Return json.RawMessage `json:"return"`
				Error  json.RawMessage `json:"error"`
			}
			if err := reader.Decode(&response); err != nil {
				t.Fatal(err)
			}
			if response.ID != command {
				continue
			}
			if len(response.Error) != 0 {
				t.Fatalf("%s: %s", command, response.Error)
			}
			if result != nil {
				if err := json.Unmarshal(response.Return, result); err != nil {
					t.Fatal(err)
				}
			}
			return
		}
	}
	call("qmp_capabilities", nil)
	var sets []struct {
		ID  int                       `json:"fdset-id"`
		FDs []struct{ Opaque string } `json:"fds"`
	}
	call("query-fdsets", &sets)
	if len(sets) != 1 || sets[0].ID != 3 || len(sets[0].FDs) != 1 || sets[0].FDs[0].Opaque != expectedGUID {
		t.Fatalf("QEMU did not receive the reserved zvol descriptor: %+v", sets)
	}
}
