//go:build linux

package cluster

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestNativeQuorumNodeService(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_QUORUM_SYSTEMD") != "1" {
		t.Skip("requires a disposable BBHyper-compatible systemd host and a Debian etcd-server archive")
	}
	compute, archive := os.Getenv("BBHYPER_TEST_CLUSTER_COMPUTE"), os.Getenv("BBHYPER_TEST_ETCD_DEB")
	if !filepath.IsAbs(compute) || !filepath.IsAbs(archive) || os.Geteuid() != 0 {
		t.Fatal("the test requires root and absolute paths to compute and the Debian archive")
	}
	run := func(input []byte, program string, args ...string) []byte {
		t.Helper()
		output, err := quorumFixtureCommand(t.Context(), input, program, args...)
		if err != nil {
			t.Fatalf("%s %v failed: %v\n%s", program, args, err, output)
		}
		return output
	}
	const (
		dropIn   = "/run/systemd/system/bbh-quorum.service.d"
		trustDir = "/etc/bbhyper/update-keys"
		agentDir = "/etc/bbhyper-agent"
	)
	paths := []string{dropIn, trustDir, agentDir, "/etc/bbhyper/ownership", quorumConfigDir, quorumStateDir, quorumCSRDir,
		"/var/lib/private/bbhyper-quorum", quorumRunDir, "/run/credentials/bbh-quorum.service",
		"/etc/systemd/system/" + quorumService, "/etc/systemd/system/multi-user.target.wants/" + quorumService,
		quorumLocalETCD}
	for _, path := range append(paths, "/usr/bin/etcd") {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("fixture requires an unused quorum installation: %s (%v)", path, err)
		}
	}
	state := run(nil, "/usr/bin/systemctl", "show", "-p", "LoadState", "--value", quorumService)
	if strings.TrimSpace(string(state)) != "not-found" {
		t.Fatalf("test unit is already registered: %s", state)
	}
	scratch, err := os.MkdirTemp("/var/lib", "bbh-quorum-proof-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		if t.Failed() {
			output, _ := quorumFixtureCommand(ctx, nil, "/usr/bin/journalctl", "--boot", "-u", quorumService, "-n", "30", "--no-pager")
			t.Logf("%s", output)
		}
		if _, err := os.Lstat("/etc/systemd/system/" + quorumService); err == nil {
			if output, err := quorumFixtureCommand(ctx, nil, "/usr/bin/systemctl", "disable", "--now", quorumService); err != nil {
				t.Errorf("stop fixture: %v: %s", err, output)
			}
		}
		for _, path := range append(paths, scratch) {
			if err := os.RemoveAll(path); err != nil {
				t.Errorf("remove fixture %s: %v", path, err)
			}
		}
		if output, err := quorumFixtureCommand(ctx, nil, "/usr/bin/systemctl", "daemon-reload"); err != nil {
			t.Errorf("reload after fixture cleanup: %v: %s", err, output)
		}
	})

	runtimeBundle, manifestID := quorumFixtureDependency(t, archive, trustDir)
	importArgs := []string{"--net", "--", compute, "quorum-node", "import-runtime", "--bundle", runtimeBundle, "--manifest"}
	if output, err := quorumFixtureCommand(t.Context(), nil, "/usr/bin/unshare", append(importArgs, strings.Repeat("0", 64))...); err == nil {
		t.Fatalf("import accepted the wrong manifest ID: %s", output)
	}
	if _, err := os.Lstat(quorumLocalETCD); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the rejected runtime import changed the installed executable: %v", err)
	}
	run(nil, "/usr/bin/unshare", append(importArgs, manifestID)...)
	run(nil, "/usr/bin/unshare", append(importArgs, manifestID)...)
	t.Logf("offline signed runtime: %s", run(nil, quorumLocalETCD, "--version"))
	if _, err := os.Lstat("/usr/bin/etcd"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the offline import changed the stock APT runtime: %v", err)
	}

	clusterID := fixtureID(1)
	trust, identity, clientTLS, ca, observer, signingKey := ownershipTestCertificatesWithSigner(t)
	defer clear(signingKey)
	var nodes [4]membershipTestNode
	for index := range nodes {
		nodes[index] = newMembershipTestNode(t, index)
	}
	for _, node := range nodes[:3] {
		node.start(t, quorumLocalETCD, clientTLS, nodes[:3], "new")
	}
	config := OwnershipConnection{ClusterID: 1, Trust: trust, ClientCert: identity,
		Endpoints: []string{nodes[0].clientURL(), nodes[1].clientURL(), nodes[2].clientURL()}}
	client, err := newQuorumClient(config)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	probe, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	initial, err := client.MemberList(probe)
	cancel()
	if err != nil || initial.Header == nil || initial.Header.ClusterId == 0 {
		t.Fatalf("read live TLS membership: %v", err)
	}
	config.ClusterID = initial.Header.ClusterId
	enableMembershipAuthorization(t, client)
	control, closeControl, err := OpenMembershipController(t.Context(), clusterID, config)
	if err != nil {
		t.Fatal(err)
	}
	defer closeControl()

	node := nodes[3]
	nodeID := fixtureID(37)
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca})
	key, err := x509.MarshalPKCS8PrivateKey(observer.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	enrollment := OwnershipEnrollment{ClusterID: clusterID, EtcdCluster: config.ClusterID, NodeID: nodeID, Endpoints: config.Endpoints,
		Certificates: caPEM, Client: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: observer.Certificate[0]}),
		ClientKey: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})}
	run(nil, "/usr/bin/install", "-d", "-m", "0700", agentDir, dropIn)
	writeQuorumFixture(t, agentDir+"/agent-id", []byte(nodeID+"\n"))

	serviceBinary := filepath.Join(scratch, "compute")
	run(nil, "/usr/bin/install", "-m", "0755", compute, serviceBinary)
	override := "[Service]\nBindReadOnlyPaths=" + serviceBinary + ":/usr/lib/bbhyper/bbhyper-compute\n"
	writeQuorumFixture(t, dropIn+"/10-fixture.conf", []byte(override))
	material := QuorumTLS{CA: caPEM}
	material.Certificate, err = os.ReadFile(clientTLS[4])
	if err != nil {
		t.Fatal(err)
	}
	material.Key, err = os.ReadFile(clientTLS[6])
	if err != nil {
		t.Fatal(err)
	}
	bundle := QuorumNodeBundle{ClusterID: clusterID, NodeID: nodeID, State: QuorumJoin, BindAddress: "127.0.0.1",
		PeerURL: node.peerURL(), ClientURL: node.clientURL(), PeerTLS: material, ClientTLS: material}
	request := QuorumProvisionRequest{MemberID: "0000000000000001", Bundle: QuorumProvisionBundle{Node: bundle, Ownership: enrollment}}
	provision := func(wantReady bool, wantCode string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 48*time.Second)
		defer cancel()
		result, err := runQuorumProvision(ctx, serviceBinary, request)
		if err != nil || !result.ValidFor(request) || result.Ready != wantReady || result.ErrorCode != wantCode {
			t.Fatalf("quorum provision: %+v, %v", result, err)
		}
	}
	provision(false, "quorum_provision_invalid")
	if _, err := os.Lstat(hostQuorumObserverDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the rejected provision changed the host enrollment: %v", err)
	}
	receipt := changeWhenHealthy(t, control, MembershipAction{ID: fixtureID(41), Kind: AddLearner, PeerURL: node.peerURL()})
	memberID, err := strconv.ParseUint(receipt.MemberID, 16, 64)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(node.peer.Close(), node.client.Close()); err != nil {
		t.Fatal(err)
	}
	request.MemberID = receipt.MemberID
	keyRequest := QuorumKeyRequest{ID: fixtureID(52), ClusterID: clusterID, NodeID: nodeID, MemberID: receipt.MemberID,
		PeerURL: bundle.PeerURL, ClientURL: bundle.ClientURL}
	certificates, err := runQuorumCertificateRequests(t.Context(), serviceBinary, keyRequest)
	if err != nil || !certificates.ValidFor(keyRequest) {
		t.Fatalf("create destination certificate requests: %v", err)
	}
	replayed, err := runQuorumCertificateRequests(t.Context(), serviceBinary, keyRequest)
	if err != nil || !bytes.Equal(quorumFixtureJSON(t, certificates), quorumFixtureJSON(t, replayed)) {
		t.Fatalf("certificate request retry changed the public keys: %v", err)
	}
	mismatched := keyRequest
	mismatched.MemberID = "0000000000000001"
	if _, err := runQuorumCertificateRequests(t.Context(), serviceBinary, mismatched); err == nil {
		t.Fatal("a different reservation reused the certificate request id")
	}
	csrFile := filepath.Join(quorumCSRDir, keyRequest.ID+".json")
	if info, err := os.Stat(csrFile); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("private request file is missing or has the wrong permissions: %v", err)
	}
	signer := filepath.Join(t.TempDir(), "authority-key.pem")
	writeQuorumFixture(t, signer, signingKey)
	args := []string{"quorum-node", "sign-certificates", "--peer-ca", clientTLS[2], "--peer-key", signer,
		"--client-ca", clientTLS[2], "--client-key", signer, "--bind", bundle.BindAddress,
		"--etcd-cluster", strconv.FormatUint(config.ClusterID, 10)}
	for _, endpoint := range config.Endpoints {
		args = append(args, "--endpoint", endpoint)
	}
	if err := decodeQuorumRecord(run(quorumFixtureJSON(t, certificates), compute, args...), &request.Bundle); err != nil ||
		request.Bundle.KeyRequestID != keyRequest.ID || len(request.Bundle.Node.PeerTLS.Key) != 0 ||
		len(request.Bundle.Node.ClientTLS.Key) != 0 || len(request.Bundle.Ownership.ClientKey) != 0 {
		t.Fatalf("signer failed to return a public bundle: %v", err)
	}
	request.MemberID = mismatched.MemberID
	provision(false, "quorum_provision_invalid")
	request.MemberID = receipt.MemberID
	peerCertificate := request.Bundle.Node.PeerTLS.Certificate
	request.Bundle.Node.PeerTLS.Certificate = request.Bundle.Node.ClientTLS.Certificate
	provision(false, "quorum_provision_invalid")
	request.Bundle.Node.PeerTLS.Certificate = peerCertificate
	if _, err := client.UserGrantRole(t.Context(), nodeID, "root"); err != nil {
		t.Fatal(err)
	}
	provision(false, "quorum_provision_invalid")
	if _, err := os.Lstat(hostQuorumObserverDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the administrative credential was published as a node identity: %v", err)
	}
	if _, err := client.UserRevokeRole(t.Context(), nodeID, "root"); err != nil {
		t.Fatal(err)
	}
	provision(true, "")
	if _, err := os.Stat(csrFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("confirmed provisioning retained the staging keys: %v", err)
	}
	plan, err := readExistingQuorumPlan()
	if err != nil {
		t.Fatal(err)
	}
	if plan.KeyBinding == nil || plan.KeyBinding.ID != keyRequest.ID {
		t.Fatal("local receipt does not bind the installed keys to the request")
	}
	ownershipInfo, err := os.Stat(filepath.Join(hostQuorumObserverDir, "client-key.pem"))
	if err != nil {
		t.Fatal(err)
	}
	provision(true, "")
	afterReplay, err := os.Stat(filepath.Join(hostQuorumObserverDir, "client-key.pem"))
	if err != nil || !os.SameFile(ownershipInfo, afterReplay) {
		t.Fatalf("provision replay replaced the existing enrollment: %v", err)
	}

	waitReady := func() string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		for ctx.Err() == nil {
			query, done := context.WithTimeout(ctx, time.Second)
			status, err := client.Status(query, bundle.ClientURL)
			done()
			active, serviceErr := quorumFixtureCommand(ctx, nil, "/usr/bin/systemctl", "is-active", quorumService)
			if err == nil && serviceErr == nil && strings.TrimSpace(string(active)) == "active" {
				if status.Header.MemberId != memberID || status.Header.ClusterId != config.ClusterID || !status.IsLearner {
					t.Fatalf("unexpected identity for the active member: %+v", status)
				}
				pid := strings.TrimSpace(string(run(nil, "/usr/bin/systemctl", "show", "-p", "MainPID", "--value", quorumService)))
				process, err := os.ReadFile(filepath.Join("/proc", pid, "status"))
				if err != nil {
					t.Fatal(err)
				}
				_, uidLine, _ := strings.Cut(string(process), "\nUid:")
				uids := strings.Fields(strings.SplitN(uidLine, "\n", 2)[0])
				if len(uids) != 4 || uids[0] == "0" || uids[1] == "0" {
					t.Fatalf("quorum runtime lacks an unprivileged user: PID %s UID %v", pid, uids)
				}
				return pid
			}
			time.Sleep(200 * time.Millisecond)
		}
		t.Fatal("the sandboxed learner did not become ready through systemd")
		return ""
	}
	first := waitReady()
	run(nil, "/usr/bin/systemctl", "restart", quorumService)
	if second := waitReady(); second == first {
		t.Fatalf("systemd restart did not replace PID %s", first)
	}
	run(quorumFixtureJSON(t, plan.Bundle), compute, "quorum-node", "configure")
	different := plan.Bundle
	different.ClientURL = nodes[0].clientURL()
	if output, err := quorumFixtureCommand(t.Context(), quorumFixtureJSON(t, different), compute, "quorum-node", "configure"); err == nil {
		t.Fatalf("silently replaced an active configuration: %s", output)
	}
	promote := MembershipAction{ID: fixtureID(42), Kind: PromoteLearner, MemberID: receipt.MemberID}
	deadline, stop := context.WithTimeout(t.Context(), 15*time.Second)
	defer stop()
	for {
		_, err := control.Change(deadline, promote)
		if err == nil {
			break
		}
		if !errors.Is(err, ErrMemberNotReady) || deadline.Err() != nil {
			t.Fatalf("promote the restarted service: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	snapshot, err := control.Snapshot(deadline)
	if err != nil || snapshot.Voters != 4 {
		t.Fatalf("expected the restarted member to add a fourth vote: %+v, %v", snapshot, err)
	}
	provision(true, "")
	t.Log("destination-generated peer, client server and observer keys survived service restart and replay")

	// Reuse the service slot on the disposable host to test initial startup.
	run(nil, "/usr/bin/systemctl", "disable", "--now", quorumService)
	for _, path := range []string{quorumConfigDir, quorumStateDir, "/var/lib/private/bbhyper-quorum"} {
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
	firstMember := newMembershipTestNode(t, 4)
	bootstrap := bundle
	bootstrap.ClusterID, bootstrap.State = fixtureID(2), QuorumBootstrap
	bootstrap.PeerURL, bootstrap.ClientURL = firstMember.peerURL(), firstMember.clientURL()
	bootstrap.InitialPeers = []QuorumPeer{{Name: bootstrap.NodeID, URL: bootstrap.PeerURL}}
	if err := errors.Join(firstMember.peer.Close(), firstMember.client.Close()); err != nil {
		t.Fatal(err)
	}
	run(quorumFixtureJSON(t, bootstrap), compute, "quorum-node", "configure")
	run(nil, "/usr/bin/systemctl", "start", quorumService)
	newConfig := OwnershipConnection{ClusterID: 1, Trust: trust, ClientCert: identity, Endpoints: []string{bootstrap.ClientURL}}
	newClient, err := newQuorumClient(newConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer newClient.Close()
	check, done := context.WithTimeout(t.Context(), 5*time.Second)
	defer done()
	members, err := newClient.MemberList(check)
	if err != nil || members.Header.ClusterId == config.ClusterID || len(members.Members) != 1 ||
		members.Members[0].Name != bootstrap.NodeID || members.Members[0].IsLearner {
		t.Fatalf("initial quorum did not elect the configured first member: %+v, %v", members, err)
	}
}

func quorumFixtureCommand(ctx context.Context, input []byte, program string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Stdin = bytes.NewReader(input)
	return cmd.CombinedOutput()
}

func quorumFixtureDependency(t *testing.T, archive, trustDir string) (string, string) {
	t.Helper()
	path := t.TempDir()
	data, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	filename := "pool/" + digest + ".deb"
	if err := os.Mkdir(filepath.Join(path, "pool"), 0700); err != nil {
		t.Fatal(err)
	}
	writeQuorumFixture(t, filepath.Join(path, filename), data)
	index := fmt.Sprintf("Package: etcd-server\nArchitecture: amd64\nFilename: %s\nSize: %d\nSHA256: %s\n", filename, len(data), digest)
	writeQuorumFixture(t, filepath.Join(path, "Packages"), []byte(index))
	manifest := map[string]any{
		"schemaVersion": 1, "product": "BBHyper", "kind": "node-dependencies", "architecture": "amd64", "debian": "trixie",
		"packages": []string{"etcd-server"},
		"index":    map[string]any{"name": "Packages", "size": len(index), "sha256": fmt.Sprintf("%x", sha256.Sum256([]byte(index)))},
		"archives": []map[string]any{{"name": filename, "size": len(data), "sha256": digest}},
	}
	payload := quorumFixtureJSON(t, manifest)
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(trustDir, 0700); err != nil {
		t.Fatal(err)
	}
	writeQuorumFixture(t, filepath.Join(trustDir, "fixture.pem"), pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: key}))
	writeQuorumFixture(t, filepath.Join(path, "node-dependencies.json"), payload)
	writeQuorumFixture(t, filepath.Join(path, "node-dependencies.sig"), []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(private, payload))))
	return path, fmt.Sprintf("%x", sha256.Sum256(payload))
}

func quorumFixtureJSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeQuorumFixture(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}
