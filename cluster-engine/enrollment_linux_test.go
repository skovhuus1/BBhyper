//go:build linux

package cluster

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestNativeOwnershipEnrollment(t *testing.T) {
	binary := os.Getenv("BBHYPER_TEST_ETCD_BINARY")
	if binary == "" || os.Geteuid() != 0 {
		t.Skip("requires etcd and root to exercise the protected destination configuration")
	}
	store, _, _, authority, _ := newOwnershipTestCluster(t, binary)
	ctx := t.Context()
	root := t.TempDir()
	if err := os.Chmod(root, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "ownership")
	id := fixtureID(33)
	vm := VM{ClusterID: fixtureID(1), ID: fixtureID(34)}
	node := NodeBoot{NodeID: id, BootID: fixtureID(35)}
	config, err := readHostOwnership(authority, vm.ClusterID)
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(authority, name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	bundle := OwnershipEnrollment{
		ClusterID: vm.ClusterID, EtcdCluster: config.ClusterID, NodeID: id, Endpoints: config.Endpoints,
		Certificates: read("ca.pem"), Client: read("client.pem"), ClientKey: read("client-key.pem"),
	}
	if err := InstallOwnershipEnrollment(ctx, root, fixtureID(36), bundle); !errors.Is(err, ErrOwnershipConfiguration) {
		t.Fatalf("mismatched enrollment node: %v", err)
	}
	foreign := bundle
	foreign.EtcdCluster++
	if err := InstallOwnershipEnrollment(ctx, root, id, foreign); !errors.Is(err, ErrConsensusIdentity) {
		t.Fatalf("mismatched etcd identity: %v", err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a rejected enrollment installed files: %v", err)
	}
	if compute := os.Getenv("BBHYPER_TEST_CLUSTER_COMPUTE"); compute != "" {
		runEnrollmentCommand(t, root, compute, bundle)
	} else if err := InstallOwnershipEnrollment(ctx, root, id, bundle); err != nil {
		t.Fatal(err)
	}
	claim, err := store.Bootstrap(ctx, vm, node)
	if err != nil {
		t.Fatal(err)
	}
	if err := AuthorizeNodeClaim(ctx, path, node, claim); err != nil {
		t.Fatalf("a normal VM ownership check rejected enrollment: %v", err)
	}
	if err := InstallOwnershipEnrollment(ctx, root, id, foreign); !errors.Is(err, ErrConsensusIdentity) {
		t.Fatalf("an enrolled host could unexpectedly switch quorum: %v", err)
	}
	lock, err := os.Open(filepath.Join(root, ".ownership-enrollment.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	replacement := bundle
	replacement.Endpoints = slices.Clone(bundle.Endpoints)
	slices.Reverse(replacement.Endpoints)
	if err := InstallOwnershipEnrollment(ctx, root, id, replacement); !errors.Is(err, unix.EWOULDBLOCK) {
		t.Fatalf("a concurrent writer was admitted: %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if err := InstallOwnershipEnrollment(ctx, root, id, replacement); err != nil {
		t.Fatal(err)
	}
	current, err := readHostOwnership(path, vm.ClusterID)
	if err != nil || !slices.Equal(current.Endpoints, replacement.Endpoints) {
		t.Fatalf("the replacement was incomplete: %v, %v", current.Endpoints, err)
	}
	if err := AuthorizeNodeClaim(ctx, path, node, claim); err != nil {
		t.Fatalf("the replacement changed VM ownership: %v", err)
	}
	extra := filepath.Join(path, "local-administrator-note")
	if err := os.WriteFile(extra, []byte("retain"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := InstallOwnershipEnrollment(ctx, root, id, bundle); !errors.Is(err, ErrOwnershipConfiguration) {
		t.Fatalf("unsafe replacement of an unknown file was allowed: %v", err)
	}
	if raw, err := os.ReadFile(extra); err != nil || string(raw) != "retain" {
		t.Fatalf("existing local file was altered: %v", err)
	}
}

func runEnrollmentCommand(t *testing.T, root, compute string, bundle OwnershipEnrollment) {
	t.Helper()
	const setup = `set -eu
destination=$1
root=$2
binary=$3
mount -t tmpfs -o mode=0755 tmpfs /etc
mkdir -p /etc/bbhyper /etc/bbhyper-agent
mount --bind "$root" /etc/bbhyper
printf '%s\n' "$destination" > /etc/bbhyper-agent/agent-id
exec "$binary" vm-ownership-enroll
`
	data, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "unshare", "--mount", "--propagation", "private", "bash", "-c",
		setup, "ownership", bundle.NodeID, root, compute)
	cmd.Stdin = bytes.NewReader(data)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ownership enrollment command: %v\n%s", err, output)
	}
}
