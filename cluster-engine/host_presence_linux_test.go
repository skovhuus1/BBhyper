//go:build linux

package cluster

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	clientv3 "go.etcd.io/etcd/client/v3"
)

func TestNativeHostPresence(t *testing.T) {
	binary := os.Getenv("BBHYPER_TEST_ETCD_BINARY")
	if binary == "" {
		t.Skip("requires etcd for three disposable local members")
	}
	_, members, _, authority, config, observer := newOwnershipTestClusterWithObserver(t, binary)
	ctx := t.Context()
	clusterID := fixtureID(1)
	node := NodeBoot{NodeID: fixtureID(37), BootID: fixtureID(87)}
	key := hostPresenceKey(clusterID, node.NodeID)
	readOnly := config
	readOnly.ClientCert = observer
	if _, err := observeHostPresence(ctx, readOnly, clusterID, node.NodeID); !errors.Is(err, ErrHostPresenceAuthorization) {
		t.Fatalf("quorum without access control was accepted: %v", err)
	}
	admin, err := newQuorumClient(config)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	enableMembershipAuthorization(t, admin)
	const role = "presence-fixture"
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err = admin.RoleAdd(ctx, role)
	check(err)
	rangeStart := hostPresencePrefix + clusterID + "/"
	_, err = admin.RoleGrantPermission(ctx, role, rangeStart, clientv3.GetPrefixRangeEnd(rangeStart), clientv3.PermissionType(clientv3.PermRead))
	check(err)
	_, err = admin.RoleGrantPermission(ctx, role, key, "", clientv3.PermissionType(clientv3.PermReadWrite))
	check(err)
	restartPrefix := key + "/restart/"
	_, err = admin.RoleGrantPermission(ctx, role, restartPrefix, clientv3.GetPrefixRangeEnd(restartPrefix), clientv3.PermissionType(clientv3.PermReadWrite))
	check(err)
	_, err = admin.UserGrantRole(ctx, node.NodeID, role)
	check(err)

	presenceClient, err := newQuorumClient(readOnly)
	check(err)
	defer presenceClient.Close()
	if _, err := presenceClient.Put(ctx, hostPresenceKey(clusterID, fixtureID(88)), "{}"); !errors.Is(err, rpctypes.ErrPermissionDenied) {
		t.Fatalf("the heartbeat identity could write another node's key: %v", err)
	}
	if _, err := presenceClient.Put(ctx, ownershipPrefix+clusterID+"/fixture", "{}"); !errors.Is(err, rpctypes.ErrPermissionDenied) {
		t.Fatalf("the heartbeat identity could modify VM ownership: %v", err)
	}
	if _, err := observeHostPresence(ctx, readOnly, fixtureID(99), node.NodeID); !errors.Is(err, rpctypes.ErrPermissionDenied) {
		t.Fatalf("another cluster was reported as missing instead of denied: %v", err)
	}
	if err := publishHostPresence(ctx, config, clusterID, NodeBoot{NodeID: fixtureID(33), BootID: node.BootID}, 6, time.Second); !errors.Is(err, ErrHostPresenceAuthorization) {
		t.Fatalf("the administrative credential was accepted as an HA node: %v", err)
	}

	work, stop := context.WithCancel(ctx)
	defer stop()
	finished := make(chan error, 1)
	go func() { finished <- publishHostPresence(work, readOnly, clusterID, node, 6, time.Second) }()
	awaitHostPresence(t, readOnly, clusterID, node.NodeID, node.BootID, 8*time.Second)
	restartID := fixtureID(759)
	check(reserveHostRestartGuard(ctx, presenceClient, config.ClusterID, clusterID, node, restartID, 10))
	other := node
	other.NodeID = fixtureID(88)
	if _, err := presenceClient.Put(ctx, hostRestartGuardKey(clusterID, other), restartID); !errors.Is(err, rpctypes.ErrPermissionDenied) {
		t.Fatalf("the heartbeat identity could delay recovery for another node: %v", err)
	}
	check(cancelHostRestartGuard(ctx, presenceClient.KV, config.ClusterID, clusterID, node, restartID))
	if recorded, err := presenceClient.Get(ctx, hostRestartGuardKey(clusterID, node)); err != nil || len(recorded.Kvs) != 0 {
		t.Fatalf("canceling the reservation left a guard: %+v, %v", recorded, err)
	}
	duplicate := node
	duplicate.BootID = fixtureID(89)
	if err := publishHostPresence(ctx, readOnly, clusterID, duplicate, 6, time.Second); !errors.Is(err, ErrHostPresenceConflict) {
		t.Fatalf("a second writer replaced a live boot: %v", err)
	}
	duplicate.NodeID = fixtureID(88)
	if err := publishHostPresence(ctx, readOnly, clusterID, duplicate, 6, time.Second); !errors.Is(err, ErrHostPresenceAuthorization) {
		t.Fatalf("a client certificate was accepted for another node: %v", err)
	}
	stop()
	select {
	case err := <-finished:
		check(err)
	case <-time.After(5 * time.Second):
		t.Fatal("canceled heartbeat did not stop")
	}
	awaitHostPresence(t, readOnly, clusterID, node.NodeID, "", 8*time.Second)
	signalTestVotes(t, members[1:], syscall.SIGSTOP)
	if _, err := observeHostPresence(ctx, readOnly, clusterID, node.NodeID); !errors.Is(err, ErrConsensusUnavailable) {
		t.Fatalf("loss of quorum was reported as trustworthy absence: %v", err)
	}
	signalTestVotes(t, members[1:], syscall.SIGCONT)
	awaitHostPresence(t, readOnly, clusterID, node.NodeID, "", 8*time.Second)
	_, err = admin.Put(ctx, key, string(quorumFixtureJSON(t, node)))
	check(err)
	if _, err := observeHostPresence(ctx, readOnly, clusterID, node.NodeID); !errors.Is(err, ErrHostPresenceConflict) {
		t.Fatalf("a permanent key was mistaken for a renewable heartbeat: %v", err)
	}
	_, err = admin.Delete(ctx, key)
	check(err)

	if os.Getenv("BBHYPER_TEST_HA_HEARTBEAT_SYSTEMD") == "1" {
		testSystemdHostHeartbeat(t, readOnly, authority, observer, clusterID, node.NodeID)
	}
}

func awaitHostPresence(t *testing.T, config OwnershipConnection, clusterID, nodeID, bootID string, wait time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		presence, err := observeHostPresence(ctx, config, clusterID, nodeID)
		if err == nil && presence.Present == (bootID != "") && presence.BootID == bootID {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("waiting for boot %q: %+v, %v", bootID, presence, err)
		case <-ticker.C:
		}
	}
}

func testSystemdHostHeartbeat(t *testing.T, config OwnershipConnection, authority string, observer tls.Certificate, clusterID, nodeID string) {
	t.Helper()
	compute := os.Getenv("BBHYPER_TEST_CLUSTER_COMPUTE")
	if os.Geteuid() != 0 || !filepath.IsAbs(compute) || authority == "" {
		t.Fatal("the heartbeat unit fixture requires root and an absolute Compute path")
	}
	const (
		agentDir = "/etc/bbhyper-agent"
		dropIn   = "/run/systemd/system/" + hostHeartbeatUnit + ".d"
		unit     = "/etc/systemd/system/" + hostHeartbeatUnit
		wants    = "/etc/systemd/system/multi-user.target.wants/" + hostHeartbeatUnit
	)
	for _, path := range []string{agentDir, hostHeartbeatOwnership, dropIn, unit, wants} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the test requires an unused heartbeat installation: %s (%v)", path, err)
		}
	}
	deadline, cancel := context.WithTimeout(t.Context(), 80*time.Second)
	defer cancel()
	run := func(tool string, args ...string) []byte {
		t.Helper()
		out, err := exec.CommandContext(deadline, tool, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", tool, args, err, out)
		}
		return out
	}
	stage, err := os.MkdirTemp("/var/lib", "bbh-heartbeat-fixture-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			log, _ := exec.Command("/usr/bin/journalctl", "--boot", "-u", hostHeartbeatUnit, "-n", "25", "--no-pager").CombinedOutput()
			t.Logf("%s", log)
		}
		_ = exec.Command("/usr/bin/systemctl", "kill", "--signal=CONT", hostHeartbeatUnit).Run()
		_ = exec.Command("/usr/bin/systemctl", "disable", "--now", hostHeartbeatUnit).Run()
		for _, path := range []string{unit, wants, agentDir, hostHeartbeatOwnership, dropIn, stage} {
			_ = os.RemoveAll(path)
		}
		_ = exec.Command("/usr/bin/systemctl", "daemon-reload").Run()
	})
	run("/usr/bin/install", "-d", "-m", "0700", agentDir, hostHeartbeatOwnership, dropIn)
	run("/usr/bin/chmod", "0755", stage)
	run("/usr/bin/install", "-m", "0755", compute, filepath.Join(stage, "compute"))
	for _, name := range []string{"quorum.json", "ca.pem"} {
		raw, err := os.ReadFile(filepath.Join(authority, name))
		if err != nil {
			t.Fatal(err)
		}
		writeQuorumFixture(t, filepath.Join(hostHeartbeatOwnership, name), raw)
	}
	key, err := x509.MarshalPKCS8PrivateKey(observer.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(key)
	writeQuorumFixture(t, filepath.Join(hostHeartbeatOwnership, "client-key.pem"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}))
	writeQuorumFixture(t, filepath.Join(hostHeartbeatOwnership, "client.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: observer.Certificate[0]}))
	writeQuorumFixture(t, filepath.Join(agentDir, "agent-id"), []byte(nodeID+"\n"))
	writeQuorumFixture(t, filepath.Join(dropIn, "10-fixture.conf"), []byte("[Service]\nExecStart=\nExecStart="+stage+"/compute run-ha-heartbeat\n"))
	var enabled HostPresence
	if err := json.Unmarshal(run(compute, "cluster-ha", "enable-heartbeat"), &enabled); err != nil || !enabled.Present || enabled.NodeID != nodeID {
		t.Fatalf("systemd heartbeat was not confirmed: %+v, %v", enabled, err)
	}
	pid := strings.TrimSpace(string(run("/usr/bin/systemctl", "show", "-p", "MainPID", "--value", hostHeartbeatUnit)))
	process, err := os.ReadFile("/proc/" + pid + "/status")
	if err != nil {
		t.Fatal(err)
	}
	_, line, found := strings.Cut(string(process), "\nUid:")
	fields := strings.Fields(strings.SplitN(line, "\n", 2)[0])
	if !found || len(fields) != 4 || fields[0] == "0" || fields[1] == "0" {
		t.Fatal("heartbeat service is not sandboxed under a dynamic user")
	}
	run("/usr/bin/systemctl", "kill", "--signal=STOP", hostHeartbeatUnit)
	awaitHostPresence(t, config, clusterID, nodeID, "", 32*time.Second)
	run("/usr/bin/systemctl", "kill", "--signal=CONT", hostHeartbeatUnit)
	awaitHostPresence(t, config, clusterID, nodeID, enabled.BootID, 18*time.Second)
	restarted := strings.TrimSpace(string(run("/usr/bin/systemctl", "show", "-p", "MainPID", "--value", hostHeartbeatUnit)))
	if restarted == "0" || restarted == pid {
		t.Fatalf("expired heartbeat did not restart under systemd: %s -> %s", pid, restarted)
	}
	var reported HostPresence
	if err := json.Unmarshal(run(compute, "cluster-ha", "host-presence", nodeID), &reported); err != nil ||
		!reported.Present || reported.BootID != enabled.BootID {
		t.Fatalf("local presence command did not confirm the renewed boot: %+v, %v", reported, err)
	}
	t.Log("systemd heartbeat ran as a dynamic UID, expired during a suspended process and returned after restart")
}
