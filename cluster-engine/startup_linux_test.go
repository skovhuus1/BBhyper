//go:build linux

package cluster

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeClusterStartup(t *testing.T) {
	etcd := os.Getenv("BBHYPER_TEST_ETCD_BINARY")
	compute := os.Getenv("BBHYPER_TEST_CLUSTER_COMPUTE")
	if etcd == "" || compute == "" {
		t.Skip("requires etcd and BBHyper Compute on a disposable Linux node with QEMU")
	}
	if os.Geteuid() != 0 {
		t.Fatal("the isolated startup fixture requires root")
	}
	store, _, _, authority, _ := newOwnershipTestCluster(t, etcd)
	ctx := t.Context()
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		t.Fatal(err)
	}
	vm := VM{ClusterID: fixtureID(1), ID: fixtureID(14)}
	source := NodeBoot{NodeID: fixtureID(15), BootID: strings.TrimSpace(string(boot))}
	claim, err := store.Bootstrap(ctx, vm, source)
	if err != nil {
		t.Fatal(err)
	}
	definition, err := json.Marshal(map[string]any{
		"version": 3, "id": vm.ID, "name": "VM ownership startup fixture", "vcpus": 1,
		"memoryMiB": 96, "diskGiB": 1, "ownership": claim,
	})
	if err != nil {
		t.Fatal(err)
	}
	definitionPath := filepath.Join(t.TempDir(), "definition.json")
	if err := os.WriteFile(definitionPath, definition, 0600); err != nil {
		t.Fatal(err)
	}
	launch := func(mode string) {
		t.Helper()
		probe, cancel := context.WithTimeout(ctx, 35*time.Second)
		defer cancel()
		output, err := exec.CommandContext(probe, "unshare", "--mount", "--propagation", "private", "bash", "-c",
			clusterStartupFixture, "fixture", compute, authority, definitionPath, vm.ID, source.NodeID, mode).CombinedOutput()
		if err != nil {
			t.Fatalf("cluster startup fixture %s: %v\n%s", mode, err, output)
		}
	}
	launch("current")
	move := Handoff{ID: fixtureID(16), Previous: claim, Destination: NodeBoot{NodeID: fixtureID(17), BootID: fixtureID(18)}}
	_, err = store.Transfer(ctx, move, testFencer(func(_ context.Context, handoff Handoff) (FenceProof, error) {
		return FenceProof{Handoff: handoff, Evidence: "test VM process stopped and isolated"}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	launch("previous")
}

const clusterStartupFixture = `set -eu
binary=$1
authority=$2
definition=$3
vm=$4
agent=$5
mode=$6
mount -t tmpfs -o mode=0755 tmpfs /etc
mount -t tmpfs -o mode=0755 tmpfs /run
mount -t tmpfs -o mode=0755 tmpfs /var/lib
mkdir -p /etc/bbhyper/vms /etc/bbhyper-agent
install -d -m 0700 /etc/bbhyper/ownership
install -m 0600 "$authority"/{quorum.json,ca.pem,client.pem,client-key.pem} /etc/bbhyper/ownership/
install -m 0644 "$definition" "/etc/bbhyper/vms/$vm.json"
printf '%s\n' "$agent" > /etc/bbhyper-agent/agent-id
install -m 0755 "$binary" /run/cluster-compute
binary=/run/cluster-compute
export STATE_DIRECTORY="/var/lib/bbhyper-guest-$vm" RUNTIME_DIRECTORY="/run/bbhyper-guest-$vm"
export INVOCATION_ID=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
install -d -o 65534 -g 65534 -m 0700 "$STATE_DIRECTORY" "$RUNTIME_DIRECTORY"
if [ "$mode" = previous ]; then
    if "$binary" network-up "$vm" >/run/decision 2>&1; then
        echo 'A former owner was authorized to start' >&2
        exit 1
    fi
    grep -F 'cluster did not authorize' /run/decision
    test ! -e "$RUNTIME_DIRECTORY/ownership.permit"
    exit 0
fi
"$binary" network-up "$vm"
test "$(stat -c '%u %a' "$RUNTIME_DIRECTORY/ownership.permit")" = '0 444'
setpriv --reuid=65534 --regid=65534 --clear-groups "$binary" run "$vm" >/run/qemu.log 2>&1 &
launcher=$!
trap 'kill -TERM "$launcher" 2>/dev/null || true; wait "$launcher" 2>/dev/null || true' EXIT
for wait in $(seq 1 50); do
    if "$binary" status "$vm" 2>/dev/null | grep -Eq '"running":true'; then
        break
    fi
    if ! kill -0 "$launcher" 2>/dev/null; then
        cat /run/qemu.log >&2
        exit 1
    fi
    sleep 0.1
done
"$binary" status "$vm" | grep -Eq '"running":true'
kill -TERM "$launcher"
wait "$launcher" || true
trap - EXIT
export INVOCATION_ID=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
if setpriv --reuid=65534 --regid=65534 --clear-groups "$binary" run "$vm" >/run/stale 2>&1; then
    echo 'A former service invocation authorized QEMU' >&2
    exit 1
fi
grep -F 'the VM owner or handoff changed' /run/stale
`
