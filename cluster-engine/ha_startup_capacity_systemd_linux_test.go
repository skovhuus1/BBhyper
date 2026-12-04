//go:build linux

package cluster

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
	"virtualization-platform/storage-engine"
)

func TestNativeHAStartupAdmission(t *testing.T) {
	etcd := os.Getenv("BBHYPER_TEST_ETCD_BINARY")
	compute := os.Getenv("BBHYPER_TEST_CLUSTER_COMPUTE")
	if etcd == "" || compute == "" || os.Getenv("BBHYPER_TEST_HA_STARTUP_SYSTEMD") != "1" {
		t.Skip("requires an isolated Linux systemd host with QEMU and BBHyper Compute installed")
	}
	if os.Geteuid() != 0 || !filepath.IsAbs(compute) || filepath.Base(compute) != "bbhyper-compute" || strings.ContainsAny(compute, " \t\r\n;%") {
		t.Fatal("the isolated startup fixture requires root and an absolute path to the BBHyper Compute executable")
	}
	const identity = "/etc/bbhyper-agent"
	const definitions = "/etc/bbhyper/vms"
	const ownership = "/etc/bbhyper/ownership"
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, directory := range []string{identity, ownership} {
		check(os.Mkdir(directory, 0700))
		t.Cleanup(func() { _ = os.RemoveAll(directory) })
	}
	store, _, _, authority, configuration, nodeCert := newOwnershipTestClusterWithObserver(t, etcd)
	ctx, cancel := context.WithTimeout(t.Context(), 85*time.Second)
	defer cancel()
	for _, name := range []string{"quorum.json", "ca.pem"} {
		data, err := os.ReadFile(filepath.Join(authority, name))
		check(err)
		writeQuorumFixture(t, filepath.Join(ownership, name), data)
		clear(data)
	}
	key, err := x509.MarshalPKCS8PrivateKey(nodeCert.PrivateKey)
	check(err)
	defer clear(key)
	writeQuorumFixture(t, ownership+"/client-key.pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}))
	writeQuorumFixture(t, ownership+"/client.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: nodeCert.Certificate[0]}))
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	check(err)
	local := NodeBoot{NodeID: fixtureID(37), BootID: strings.TrimSpace(string(boot))}
	writeQuorumFixture(t, identity+"/agent-id", []byte(local.NodeID+"\n"))
	clusterID := fixtureID(1)
	protected := VM{ClusterID: clusterID, ID: fixtureID(752)}
	claim, err := store.Bootstrap(ctx, protected, local)
	check(err)
	client, err := newQuorumClient(configuration)
	check(err)
	defer client.Close()
	lease, err := client.Grant(ctx, 90)
	check(err)
	_, err = client.Put(ctx, hostPresenceKey(clusterID, local.NodeID),
		string(quorumFixtureJSON(t, local)), clientv3.WithLease(lease.ID))
	check(err)
	resources := HAResources{VCPUs: 1, MemoryMiB: 128}
	reserve := fixtureID(753)
	_, err = store.changeHAProtection(ctx, HAProtectionChange{VM: protected, OperationID: fixtureID(754), Plan: &HAPlan{
		Source: claim, Destinations: []string{reserve}, DefinitionRevision: strings.Repeat("a", 64), Resources: resources,
		DiskBytes: 1 << 30, Volume: storage.VMVolumeRef{PoolGUID: "100", VolumeGUID: "200"},
	}})
	check(err)
	_, err = store.changeHAAdmission(ctx, HAAdmissionChange{ClusterID: clusterID, OperationID: fixtureID(755),
		Plan: &HAAdmissionPlan{Failures: 1, Hosts: []HAHostBudget{
			{NodeID: local.NodeID, Available: resources, GuestLimit: HAResources{VCPUs: 2, MemoryMiB: 256}},
			{NodeID: reserve, Available: resources},
		}}})
	check(err)
	enableMembershipAuthorization(t, client)
	const role = "startup-capacity-fixture"
	_, err = client.RoleAdd(ctx, role)
	check(err)
	prefix := haProtectionPrefix + clusterID + "/"
	_, err = client.RoleGrantPermission(ctx, role, prefix, clientv3.GetPrefixRangeEnd(prefix), clientv3.PermissionType(clientv3.PermRead))
	check(err)
	_, err = client.UserGrantRole(ctx, local.NodeID, role)
	check(err)
	ordinary := []string{fixtureID(756), fixtureID(757)}
	for _, vm := range []string{ordinary[0], ordinary[1], protected.ID} {
		path := filepath.Join(definitions, vm+".json")
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("expected an unused fixture definition at %s: %v", path, err)
		}
		definition := map[string]any{"version": 1, "id": vm, "name": "BBHyper startup capacity fixture", "vcpus": 1, "memoryMiB": 128, "diskGiB": 1}
		if vm == protected.ID {
			definition["version"], definition["ownership"] = 3, claim
		}
		check(os.WriteFile(path, quorumFixtureJSON(t, definition), 0644))
		dropIn := filepath.Join("/etc/systemd/system", "bbhyper-vm@"+vm+".service.d")
		t.Cleanup(func() { _ = os.Remove(path) })
		check(os.Mkdir(dropIn, 0755))
		t.Cleanup(func() {
			unit := "bbhyper-vm@" + vm + ".service"
			_ = exec.Command("systemctl", "stop", unit).Run()
			_ = exec.Command("systemctl", "reset-failed", unit).Run()
			_ = exec.Command("systemctl", "clean", "--what=state", unit).Run()
			_ = os.RemoveAll(dropIn)
			_ = exec.Command("systemctl", "daemon-reload").Run()
		})
		unit := fmt.Sprintf("[Service]\nExecStartPre=\nExecStartPre=+%s network-up %%i\nExecStart=\nExecStart=%s run %%i\nExecStopPost=\nExecStopPost=+%s network-down %%i\n", compute, compute, compute)
		check(os.WriteFile(filepath.Join(dropIn, "90-bbh-admission-fixture.conf"), []byte(unit), 0644))
	}
	check(exec.CommandContext(ctx, "systemctl", "daemon-reload").Run())
	type result struct {
		id     string
		output string
		err    error
	}
	completed := make(chan result, len(ordinary))
	for _, id := range ordinary {
		go func() {
			out, err := exec.CommandContext(ctx, compute, "start", id).CombinedOutput()
			completed <- result{id: id, output: string(out), err: err}
		}()
	}
	var running, blocked string
	journal := func(id string) []byte {
		t.Helper()
		output, _ := exec.CommandContext(ctx, "journalctl", "--no-pager", "-n", "25", "-u",
			"bbhyper-vm@"+id+".service").CombinedOutput()
		return output
	}
	for range ordinary {
		result := <-completed
		var exit *exec.ExitError
		switch {
		case result.err == nil && running == "":
			running = result.id
		case errors.As(result.err, &exit) && exit.ExitCode() == 76 && blocked == "":
			blocked = result.id
		default:
			t.Fatalf("unexpected result for %s: %v\n%s\n%s", result.id, result.err, result.output, journal(result.id))
		}
	}
	if running == "" || blocked == "" {
		t.Fatalf("wanted one ordinary guest running and one declined: running=%s, declined=%s", running, blocked)
	}
	start := func(id string) {
		t.Helper()
		if output, err := exec.CommandContext(ctx, compute, "start", id).CombinedOutput(); err != nil {
			t.Fatalf("start %s: %v\n%s\n%s", id, err, output, journal(id))
		}
	}
	start(protected.ID)
	check(exec.CommandContext(ctx, "systemctl", "stop", "bbhyper-vm@"+running+".service").Run())
	start(blocked)
	t.Log("one ordinary guest was refused while the protected guest started; stopping the first ordinary guest released its capacity")
}
