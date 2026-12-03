//go:build linux

package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	clientv3 "go.etcd.io/etcd/client/v3"
	"go.etcd.io/etcd/client/v3/concurrency"
)

func TestNativeQuorumMembership(t *testing.T) {
	binary := os.Getenv("BBHYPER_TEST_ETCD_BINARY")
	if binary == "" {
		t.Skip("requires etcd for four disposable members with mutually authenticated peers")
	}
	clusterID := fixtureID(1)
	trust, identity, clientTLS, ca, observer := ownershipTestCertificates(t)
	nodes := make([]membershipTestNode, 4)
	for index := range nodes {
		nodes[index] = newMembershipTestNode(t, index)
	}
	for _, node := range nodes[:3] {
		node.start(t, binary, clientTLS, nodes[:3], "new")
	}
	config := OwnershipConnection{Trust: trust, ClientCert: identity,
		Endpoints: []string{nodes[0].clientURL(), nodes[1].clientURL(), nodes[2].clientURL()}}
	client, err := newQuorumClient(OwnershipConnection{
		ClusterID: 1, Trust: config.Trust, ClientCert: config.ClientCert, Endpoints: config.Endpoints[:1],
	})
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
	ctx := t.Context()
	if _, closeWrong, err := OpenMembershipController(ctx, clusterID, config); !errors.Is(err, ErrMembershipAuthorization) {
		if closeWrong != nil {
			_ = closeWrong()
		}
		t.Fatalf("membership accepted a quorum without role-based authorization: %v", err)
	}
	enableMembershipAuthorization(t, client)
	control, closeControl, err := OpenMembershipController(ctx, clusterID, config)
	if err != nil {
		t.Fatal(err)
	}
	defer closeControl()
	bad := config
	bad.ClusterID ^= 1 << 63
	if _, closeWrong, err := OpenMembershipController(ctx, clusterID, bad); !errors.Is(err, ErrConsensusIdentity) {
		if closeWrong != nil {
			_ = closeWrong()
		}
		t.Fatalf("membership accepted another cluster: %v", err)
	}
	first, err := control.Snapshot(ctx)
	if err != nil || len(first.Members) != 3 || first.Voters != 3 || first.VotesRequired != 2 ||
		first.Pending != nil || first.LeaderID == "" {
		t.Fatalf("initial membership = %+v, %v", first, err)
	}
	vm := VM{ClusterID: clusterID, ID: fixtureID(38)}
	ownership := newOwnershipStore(client.KV, config.ClusterID)
	claim, err := ownership.Bootstrap(ctx, vm, NodeBoot{NodeID: fixtureID(35), BootID: fixtureID(39)})
	if err != nil {
		t.Fatal(err)
	}
	removeVoter := MembershipAction{ID: fixtureID(40), Kind: RemoveMember}
	for _, member := range first.Members {
		if member.ID != first.LeaderID && !slices.Contains(member.PeerURLs, nodes[0].peerURL()) {
			removeVoter.MemberID = member.ID
			break
		}
	}
	if _, err := control.Change(ctx, removeVoter); !errors.Is(err, ErrMembershipUnsafe) {
		t.Fatalf("a three-vote cluster admitted a voter removal: %v", err)
	}
	add := MembershipAction{ID: fixtureID(41), Kind: AddLearner, PeerURL: nodes[3].peerURL()}
	restricted := config
	restricted.ClientCert = observer
	if os.Geteuid() == 0 {
		local := writeHostOwnershipFixture(t, restricted, ca)
		administrator := writeHostOwnershipFixture(t, config, ca)
		if bound, err := hostQuorumManagement(local, administrator, fixtureID(37), clusterID); err != nil ||
			bound.ClusterID != config.ClusterID || !slices.Equal(bound.ClientCert.Certificate[0], identity.Certificate[0]) {
			t.Fatalf("the enrolled host could not bind its local admin identity: %v", err)
		}
		if _, err := hostQuorumManagement(local, administrator, fixtureID(36), clusterID); !errors.Is(err, ErrHostMembershipDisabled) {
			t.Fatalf("wrong host identity was permitted to use the admin credential: %v", err)
		}
		unrelated := config
		unrelated.ClusterID ^= 1 << 63
		if _, err := hostQuorumManagement(local, writeHostOwnershipFixture(t, unrelated, ca), fixtureID(37), clusterID); !errors.Is(err, ErrHostMembershipDisabled) {
			t.Fatalf("different Raft identity was permitted to use the admin credential: %v", err)
		}
	}
	unprivileged, closeRestricted, err := OpenMembershipController(ctx, clusterID, restricted)
	if err == nil {
		_, err = unprivileged.Change(ctx, add)
		_ = closeRestricted()
	}
	if !errors.Is(err, rpctypes.ErrPermissionDenied) {
		t.Fatalf("the VM-observer certificate could administer quorum membership: %v", err)
	}
	session, err := concurrency.NewSession(client, concurrency.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	lock := concurrency.NewMutex(session, control.prefix+"lock")
	if err := lock.TryLock(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := control.Change(ctx, add); !errors.Is(err, ErrMembershipPending) {
		t.Fatalf("a second membership controller bypassed the lock: %v", err)
	}
	if err := lock.Unlock(ctx); err != nil {
		t.Fatal(err)
	}
	var added MembershipReceipt
	if compute := os.Getenv("BBHYPER_TEST_CLUSTER_COMPUTE"); compute != "" && os.Geteuid() == 0 {
		authority := writeHostOwnershipFixture(t, config, ca)
		added = runMembershipAdd(t, compute, authority, clusterID, add)
	} else {
		added = changeWhenHealthy(t, control, add)
	}
	if added.Action != add || added.MemberID == "" {
		t.Fatalf("invalid learner receipt: %+v", added)
	}
	addedSnapshot, err := control.Snapshot(ctx)
	if err != nil || len(addedSnapshot.Members) != 4 || addedSnapshot.Voters != 3 || addedSnapshot.VotesRequired != 2 {
		t.Fatalf("learner changed quorum: %+v, %v", addedSnapshot, err)
	}
	if again, err := control.Change(ctx, add); err != nil || again != added {
		t.Fatalf("add replay = %+v, %v", again, err)
	}
	promote := MembershipAction{ID: fixtureID(42), Kind: PromoteLearner, MemberID: added.MemberID}
	if _, err := control.Change(ctx, promote); !errors.Is(err, ErrMemberNotReady) {
		t.Fatalf("parked learner was considered ready: %v", err)
	}
	nodes[3].start(t, binary, clientTLS, nodes, "existing")
	deadline, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	for {
		_, err := control.Change(deadline, promote)
		if err == nil {
			break
		}
		if !errors.Is(err, ErrMemberNotReady) || deadline.Err() != nil {
			t.Fatalf("promote synchronized learner: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	expanded, err := control.Snapshot(ctx)
	if err != nil || expanded.Voters != 4 || expanded.VotesRequired != 3 || expanded.Pending != nil {
		t.Fatalf("promoted membership = %+v, %v", expanded, err)
	}
	reserved, err := json.Marshal(removeVoter)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Put(ctx, control.prefix+"pending", string(reserved)); err != nil {
		t.Fatal(err)
	}
	if _, err := control.Recover(ctx, removeVoter); !errors.Is(err, ErrMembershipPending) {
		t.Fatalf("recovery repeated a reserved removal without approval: %v", err)
	}
	if current, err := control.Snapshot(ctx); err != nil || current.Voters != 4 ||
		current.Pending == nil || *current.Pending != removeVoter {
		t.Fatalf("unapproved recovery changed the voter set: %+v, %v", current, err)
	}
	if result := changeWhenHealthy(t, control, removeVoter); result.MemberID != removeVoter.MemberID {
		t.Fatalf("remove voter with three remaining votes = %+v", result)
	}
	remaining, err := control.Snapshot(ctx)
	if err != nil || remaining.Voters != 3 || len(remaining.Members) != 3 || remaining.VotesRequired != 2 {
		t.Fatalf("remaining membership = %+v, %v", remaining, err)
	}

	unstarted := newMembershipTestNode(t, 4)
	interrupted := MembershipAction{ID: fixtureID(43), Kind: AddLearner, PeerURL: unstarted.peerURL()}
	raw, err := json.Marshal(interrupted)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Put(ctx, control.prefix+"pending", string(raw)); err != nil {
		t.Fatal(err)
	}
	recovery, stopRecovery := context.WithTimeout(ctx, 15*time.Second)
	defer stopRecovery()
	var lost *clientv3.MemberAddResponse
	for {
		lost, err = client.MemberAddAsLearner(recovery, []string{interrupted.PeerURL})
		if err == nil {
			break
		}
		if !errors.Is(err, rpctypes.ErrUnhealthy) || recovery.Err() != nil {
			t.Fatalf("simulate an applied add with a lost response: %v", err)
		}
		time.Sleep(250 * time.Millisecond)
	}
	if pending, err := control.Snapshot(ctx); err != nil || pending.Pending == nil || *pending.Pending != interrupted {
		t.Fatalf("pending operation was not visible: %+v, %v", pending, err)
	}
	conflict := MembershipAction{ID: fixtureID(44), Kind: RemoveMember, MemberID: fmt.Sprintf("%016x", lost.Member.ID)}
	if _, err := control.Change(ctx, conflict); !errors.Is(err, ErrMembershipPending) {
		t.Fatalf("another operation superseded a pending change: %v", err)
	}
	recovered, err := control.Recover(ctx, interrupted)
	if err != nil || recovered.MemberID != conflict.MemberID {
		t.Fatalf("recover a committed add with no receipt = %+v, %v", recovered, err)
	}
	conflictingReplay := interrupted
	conflictingReplay.PeerURL = newMembershipTestNode(t, 5).peerURL()
	if _, err := control.Change(ctx, conflictingReplay); !errors.Is(err, ErrMembershipConflict) {
		t.Fatalf("replayed operation ID was reused for a different peer: %v", err)
	}
	if result := changeWhenHealthy(t, control, conflict); result.MemberID != conflict.MemberID {
		t.Fatalf("remove non-voting learner = %+v", result)
	}
	if err := ownership.Authorize(ctx, claim); err != nil {
		t.Fatalf("membership changes invalidated an existing VM owner: %v", err)
	}
	leaderTarget, valid := membershipID(added.MemberID)
	if !valid {
		t.Fatal("invalid id for leadership transfer")
	}
	leadership, stopLeadership := context.WithTimeout(ctx, 15*time.Second)
	defer stopLeadership()
	if _, err := control.client.MoveLeader(leadership, leaderTarget); err != nil {
		t.Fatalf("move leadership to the promoted voter: %v", err)
	}
	if _, err := control.Change(leadership, interrupted); !errors.Is(err, ErrMembershipLeader) {
		t.Fatalf("the old leader still accepted membership administration: %v", err)
	}
	config.Endpoints = append(config.Endpoints, nodes[3].clientURL())
	newLeader, closeNewLeader, err := OpenMembershipController(leadership, clusterID, config)
	if err != nil {
		t.Fatal(err)
	}
	defer closeNewLeader()
	visible, err := newLeader.Snapshot(leadership)
	if err != nil || visible.LeaderID != added.MemberID || visible.Voters != 3 || visible.Pending != nil {
		t.Fatalf("membership after leadership transfer = %+v, %v", visible, err)
	}
	if replay, err := newLeader.Change(leadership, interrupted); err != nil || replay != recovered {
		t.Fatalf("new leader did not retain the old receipt: %+v, %v", replay, err)
	}
}

func enableMembershipAuthorization(t *testing.T, client *clientv3.Client) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := client.RoleAdd(ctx, "root")
	check(err)
	_, err = client.RoleAdd(ctx, "vm-observer")
	check(err)
	_, err = client.RoleGrantPermission(ctx, "vm-observer", ownershipPrefix, clientv3.GetPrefixRangeEnd(ownershipPrefix), clientv3.PermissionType(clientv3.PermRead))
	check(err)
	for username, role := range map[string]string{"root": "root", fixtureID(33): "root", fixtureID(37): "vm-observer"} {
		_, err = client.UserAddWithOptions(ctx, username, "", &clientv3.UserAddOptions{NoPassword: true})
		check(err)
		_, err = client.UserGrantRole(ctx, username, role)
		check(err)
	}
	_, err = client.AuthEnable(ctx)
	check(err)
}

func changeWhenHealthy(t *testing.T, controller *MembershipController, action MembershipAction) MembershipReceipt {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for {
		receipt, err := controller.Change(ctx, action)
		if err == nil {
			return receipt
		}
		if !errors.Is(err, rpctypes.ErrUnhealthy) || ctx.Err() != nil {
			t.Fatalf("apply %s: %v", action.Kind, err)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

type membershipTestNode struct {
	name   string
	peer   net.Listener
	client net.Listener
}

func newMembershipTestNode(t *testing.T, index int) membershipTestNode {
	t.Helper()
	return membershipTestNode{name: fmt.Sprintf("tls-member-%d", index+1), peer: reserveTestEndpoint(t), client: reserveTestEndpoint(t)}
}

func (n membershipTestNode) peerURL() string   { return "https://" + n.peer.Addr().String() }
func (n membershipTestNode) clientURL() string { return "https://" + n.client.Addr().String() }

func (n membershipTestNode) start(t *testing.T, binary string, clientTLS []string, members []membershipTestNode, state string) *os.Process {
	t.Helper()
	seeds := make([]string, 0, len(members))
	for _, member := range members {
		seeds = append(seeds, member.name+"="+member.peerURL())
	}
	ca, cert, key := clientTLS[slices.Index(clientTLS, "--trusted-ca-file")+1],
		clientTLS[slices.Index(clientTLS, "--cert-file")+1], clientTLS[slices.Index(clientTLS, "--key-file")+1]
	root := t.TempDir()
	log, err := os.Create(filepath.Join(root, "etcd.log"))
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"--name", n.name, "--data-dir", filepath.Join(root, "data"),
		"--listen-peer-urls", n.peerURL(), "--initial-advertise-peer-urls", n.peerURL(),
		"--listen-client-urls", n.clientURL(), "--advertise-client-urls", n.clientURL(),
		"--initial-cluster", strings.Join(seeds, ","), "--initial-cluster-state", state,
		"--initial-cluster-token", fixtureID(46), "--log-level", "error", "--strict-reconfig-check=true",
		"--peer-client-cert-auth", "--peer-trusted-ca-file", ca, "--peer-cert-file", cert, "--peer-key-file", key}
	args = append(args, clientTLS...)
	ctx, cancel := context.WithCancel(t.Context())
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Stdout, cmd.Stderr = log, log
	_ = n.peer.Close()
	_ = n.client.Close()
	if err := cmd.Start(); err != nil {
		cancel()
		_ = log.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		_ = cmd.Wait()
		_ = log.Close()
		if t.Failed() {
			if data, err := os.ReadFile(log.Name()); err == nil && len(data) != 0 {
				t.Logf("%s: %s", n.name, data)
			}
		}
	})
	return cmd.Process
}

func runMembershipAdd(t *testing.T, compute, authority, clusterID string, action MembershipAction) MembershipReceipt {
	t.Helper()
	const setup = `set -eu
authority=$1
binary=$2
shift 2
mount -t tmpfs -o mode=0755 tmpfs /etc
install -d -m 0700 /etc/bbhyper/quorum-admin
install -m 0600 "$authority"/* /etc/bbhyper/quorum-admin/
exec "$binary" cluster-membership add-learner "$@"
`
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	for {
		cmd := exec.CommandContext(ctx, "unshare", "--mount", "--propagation", "private", "bash", "-c",
			setup, "membership", authority, compute, "--cluster", clusterID, "--operation", action.ID, "--peer", action.PeerURL)
		output, err := cmd.CombinedOutput()
		if err == nil {
			var receipt MembershipReceipt
			if err := json.Unmarshal(output, &receipt); err != nil {
				t.Fatalf("decode the membership receipt: %v\n%s", err, output)
			}
			return receipt
		}
		message := strings.TrimSpace(string(output))
		if !strings.HasSuffix(message, rpctypes.ErrUnhealthy.Error()) ||
			strings.HasPrefix(message[strings.LastIndex(message, "\n")+1:], ErrMembershipPending.Error()) || ctx.Err() != nil {
			t.Fatalf("membership command: %v\n%s", err, output)
		}
		time.Sleep(250 * time.Millisecond)
	}
}
