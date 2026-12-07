//go:build linux

package cluster

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeQuorumMetadataSnapshot(t *testing.T) {
	etcd := os.Getenv("BBHYPER_TEST_ETCD_BINARY")
	restore := os.Getenv("BBHYPER_TEST_ETCD_RESTORE")
	backup := os.Getenv("BBHYPER_TEST_QUORUM_METADATA_BACKUP")
	if etcd == "" || restore == "" || backup == "" || os.Geteuid() != 0 {
		t.Skip("requires etcd, etcdutl, the platform backup test binary and root")
	}
	trust, identity, clientTLS, ca, observer := ownershipTestCertificates(t)
	nodes := []membershipTestNode{newMembershipTestNode(t, 0), newMembershipTestNode(t, 1), newMembershipTestNode(t, 2)}
	config := OwnershipConnection{ClusterID: 1, Trust: trust, ClientCert: identity}
	var members []*os.Process
	for _, node := range nodes {
		config.Endpoints = append(config.Endpoints, node.clientURL())
		members = append(members, node.start(t, etcd, clientTLS, nodes, "new"))
	}

	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	admin, err := newQuorumClient(config)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	membership, err := admin.MemberList(ctx)
	if err != nil || membership.Header == nil || membership.Header.ClusterId == 0 {
		t.Fatalf("read disposable quorum identity: %v", err)
	}
	config.ClusterID = membership.Header.ClusterId
	root := t.TempDir()
	directory := filepath.Join(root, "etc", "bbhyper")
	for _, dir := range []string{directory, filepath.Join(root, "etc", "bbhyper-agent")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	observedConfig := config
	observedConfig.ClientCert = observer
	for name, credential := range map[string]OwnershipConnection{"ownership": observedConfig, "quorum-admin": config} {
		if err := os.Rename(writeHostOwnershipFixture(t, credential, ca), filepath.Join(directory, name)); err != nil {
			t.Fatal(err)
		}
	}
	node := fixtureID(37)
	if err := os.WriteFile(filepath.Join(root, "etc", "bbhyper-agent", "agent-id"), []byte(node+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "version"), []byte("BBHyper 0.1.0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := WriteHostQuorumSnapshot(ctx, directory, node, io.Discard); !errors.Is(err, ErrMembershipAuthorization) {
		t.Fatalf("snapshot authorized before etcd auth was enabled: %v", err)
	}
	enableMembershipAuthorization(t, admin)
	if err := WriteHostQuorumSnapshot(ctx, directory, fixtureID(44), io.Discard); !errors.Is(err, ErrHostMembershipDisabled) {
		t.Fatalf("a different node identity exported quorum state: %v", err)
	}
	if err := writeQuorumSnapshot(ctx, observedConfig, io.Discard); !errors.Is(err, ErrMembershipAuthorization) {
		t.Fatalf("observer credentials exported quorum state: %v", err)
	}

	vm := VM{ClusterID: fixtureID(1), ID: fixtureID(515)}
	owner := NodeBoot{NodeID: fixtureID(39), BootID: fixtureID(50)}
	store := newOwnershipStore(admin.KV, config.ClusterID)
	claim, err := store.Bootstrap(ctx, vm, owner)
	if err != nil {
		t.Fatal(err)
	}
	retired := VM{ClusterID: vm.ClusterID, ID: fixtureID(516)}
	if _, err := store.Bootstrap(ctx, retired, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Delete(ctx, retired.key()); err != nil {
		t.Fatal(err)
	}
	// The vault still needs a current snapshot with one member unavailable.
	if err := members[2].Kill(); err != nil {
		t.Fatal(err)
	}
	if read, err := store.Observe(ctx, vm); err != nil || read.Claim != claim {
		t.Fatalf("two-member quorum did not retain the VM claim: %+v, %v", read, err)
	}
	output := filepath.Join(t.TempDir(), "staged")
	run := exec.CommandContext(ctx, backup, "-test.v", "-test.run", "^TestPlatformQuorumBackupFixture$")
	run.Env = append(os.Environ(), "BBHYPER_TEST_QUORUM_SOURCE="+root, "BBHYPER_TEST_QUORUM_STAGE="+output)
	if body, err := run.CombinedOutput(); err != nil {
		t.Fatalf("capture and stage the actual quorum backup: %v\n%s", err, body)
	} else {
		t.Logf("%s", body)
	}

	replacement := newMembershipTestNode(t, 7)
	endpoint := replacement.clientURL()
	peer := "http://" + replacement.peer.Addr().String()
	seed := replacement.name + "=" + peer
	instance := filepath.Join(t.TempDir(), "replacement")
	cmd := exec.CommandContext(ctx, restore, "snapshot", "restore", filepath.Join(output, "quorum.etcd.db"),
		"--data-dir", instance, "--name", replacement.name,
		"--initial-cluster", seed, "--initial-advertise-peer-urls", peer, "--initial-cluster-token", fixtureID(520))
	if body, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("restore the checksum-protected staged snapshot: %v\n%s", err, body)
	}

	_ = replacement.peer.Close()
	_ = replacement.client.Close()
	restored, stop := context.WithCancel(ctx)
	defer stop()
	cmd = exec.CommandContext(restored, etcd, append([]string{"--name", replacement.name, "--data-dir", instance,
		"--listen-peer-urls", peer, "--initial-advertise-peer-urls", peer, "--listen-client-urls", endpoint,
		"--advertise-client-urls", endpoint, "--initial-cluster", seed, "--log-level", "error"}, clientTLS...)...)
	serverLog, err := os.Create(filepath.Join(t.TempDir(), "restored-etcd.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer serverLog.Close()
	cmd.Stdout, cmd.Stderr = serverLog, serverLog
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stop()
		_ = cmd.Wait()
		if t.Failed() {
			if data, err := os.ReadFile(serverLog.Name()); err == nil && len(data) != 0 {
				t.Logf("restored etcd:\n%s", data)
			}
		}
	}()
	newConfig := config
	newConfig.Endpoints = []string{endpoint}
	recovered, err := newQuorumClient(newConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer recovered.Close()
	recoveryProbe, stopProbe := context.WithTimeout(ctx, 10*time.Second)
	defer stopProbe()
	current, err := recovered.MemberList(recoveryProbe)
	if err != nil || current.Header == nil || current.Header.ClusterId == 0 || current.Header.ClusterId == config.ClusterID {
		t.Fatalf("restored etcd must form an independent cluster: %+v, %v", current, err)
	}
	recoveredStore := newOwnershipStore(recovered.KV, current.Header.ClusterId)
	observed, err := recoveredStore.Observe(ctx, vm)
	if err != nil || observed.Claim != claim {
		t.Fatalf("restored quorum has wrong VM ownership: %+v, %v", observed, err)
	}
	t.Log("BBHYPER_QUORUM_METADATA_RESTORED_OK Verified authenticated snapshot with two voters and the same VM ownership in an independent restored quorum")

	rawConfig, err := os.ReadFile(filepath.Join(output, "node", "etc", "bbhyper", "quorum-admin", "quorum.json"))
	if err != nil {
		t.Fatal(err)
	}
	snapshotPath := filepath.Join(output, "quorum.etcd.db")
	snapshot, err := os.Open(snapshotPath)
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Close()
	if err := os.Remove(snapshotPath); err != nil {
		t.Fatal(err)
	}
	evidence, err := ReadArchivedQuorumState(ctx, fmt.Sprintf("/proc/self/fd/%d", snapshot.Fd()), rawConfig)
	if err != nil || evidence.EtcdCluster != config.ClusterID || evidence.ClusterID != vm.ClusterID ||
		len(evidence.Claims) != 1 || evidence.Claims[0].Ownership.Claim != claim {
		t.Fatalf("offline recovery evidence has the wrong identity or includes a deleted claim: %+v, %v", evidence, err)
	}
	digest, err := os.ReadFile(filepath.Join(output, "archive.sha256"))
	if err != nil {
		t.Fatal(err)
	}
	testNativeQuorumRecoveryHold(t, ctx, etcd, node, string(digest), evidence, claim, retired)

	if err := members[1].Kill(); err != nil {
		t.Fatal(err)
	}
	disconnected, stopDisconnected := context.WithTimeout(ctx, 5*time.Second)
	defer stopDisconnected()
	var stale bytes.Buffer
	if err := WriteHostQuorumSnapshot(disconnected, directory, node, &stale); !errors.Is(err, ErrConsensusUnavailable) || stale.Len() != 0 {
		t.Fatalf("snapshot published without a majority: bytes=%d, error=%v", stale.Len(), err)
	}
	t.Log("BBHYPER_QUORUM_METADATA_NO_MAJORITY_OK Refused a new snapshot when only one voter remained")
}
