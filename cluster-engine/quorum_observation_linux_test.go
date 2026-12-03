//go:build linux

package cluster

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestNativeQuorumObservation(t *testing.T) {
	binary := os.Getenv("BBHYPER_TEST_ETCD_BINARY")
	if binary == "" || os.Geteuid() != 0 {
		t.Skip("requires etcd and root to exercise the protected host directory")
	}
	trust, identity, clientTLS, ca, observer := ownershipTestCertificates(t)
	nodes := []membershipTestNode{newMembershipTestNode(t, 0), newMembershipTestNode(t, 1), newMembershipTestNode(t, 2)}
	config := OwnershipConnection{ClusterID: 1, Trust: trust, ClientCert: identity}
	var members []*os.Process
	for _, node := range nodes {
		config.Endpoints = append(config.Endpoints, node.clientURL())
		members = append(members, node.start(t, binary, clientTLS, nodes, "new"))
	}
	admin, err := newQuorumClient(config)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	discover, stop := context.WithTimeout(t.Context(), 15*time.Second)
	initial, err := admin.MemberList(discover)
	stop()
	if err != nil || initial.Header == nil || initial.Header.ClusterId == 0 {
		t.Fatalf("read live TLS membership: %v", err)
	}
	config.ClusterID, config.ClientCert = initial.Header.ClusterId, observer
	directory := writeHostOwnershipFixture(t, config, ca)
	nodeID := fixtureID(37)
	read := func(directory, nodeID string, expected string) QuorumObservation {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		result := observeHostQuorum(ctx, directory, nodeID)
		if !result.Valid() || result.State != expected {
			t.Fatalf("read %s: %+v", expected, result)
		}
		return result
	}
	read(filepath.Join(directory, "absent"), nodeID, QuorumUnconfigured)
	read(directory, fixtureID(36), QuorumConfigurationError)
	read(directory, nodeID, QuorumAuthorizationDisabled)
	enableMembershipAuthorization(t, admin)

	checkMembership := func(status QuorumObservation) {
		t.Helper()
		if status.ClusterID != fixtureID(1) || status.Voters != 3 || status.VotesRequired != 2 || len(status.Members) != 3 {
			t.Fatalf("invalid three-member quorum: %+v", status)
		}
	}
	initialObservation := read(directory, nodeID, QuorumConfirmed)
	checkMembership(initialObservation)
	if initialObservation.LeaderID == "" {
		t.Fatalf("leader was not identified: %+v", initialObservation)
	}
	for _, member := range initialObservation.Members {
		if !member.ContactConfirmed || member.Learner {
			t.Fatalf("unexpected member observation: %+v", member)
		}
	}
	single := config
	single.Endpoints = config.Endpoints[:1]
	singleStatus := read(writeHostOwnershipFixture(t, single, ca), nodeID, QuorumConfirmed)
	checkMembership(singleStatus)
	contacts := 0
	for _, member := range singleStatus.Members {
		if member.ContactConfirmed {
			contacts++
		}
	}
	if contacts != 1 {
		t.Fatalf("the agent must only probe enrolled endpoints: %+v", singleStatus)
	}
	wrongCluster := config
	wrongCluster.ClusterID ^= 1 << 63
	read(writeHostOwnershipFixture(t, wrongCluster, ca), nodeID, QuorumUnavailable)

	pause := func(signal os.Signal) error {
		return errors.Join(members[1].Signal(signal), members[2].Signal(signal))
	}
	if err := pause(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pause(syscall.SIGCONT) })
	lost := read(directory, nodeID, QuorumUnavailable)
	if len(lost.Members) != 0 || lost.LeaderID != "" || lost.Voters != 0 {
		t.Fatalf("lost quorum displayed a previous membership as current: %+v", lost)
	}
	if err := pause(syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}
	recovered := read(directory, nodeID, QuorumConfirmed)
	checkMembership(recovered)
	if !recovered.ObservedAt.After(lost.ObservedAt) {
		t.Fatalf("quorum recovery did not produce a new observation: %+v", recovered)
	}
}
