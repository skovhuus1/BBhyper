//go:build linux

package cluster

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNativeRedfishFencing(t *testing.T) {
	binary := os.Getenv("BBHYPER_TEST_ETCD_BINARY")
	if binary == "" || os.Geteuid() != 0 {
		t.Skip("requires etcd and root to exercise the protected destination configuration")
	}
	store, _, _, authority, _ := newOwnershipTestCluster(t, binary)
	ctx := t.Context()
	vm := VM{ClusterID: fixtureID(1), ID: fixtureID(20)}
	source := NodeBoot{NodeID: fixtureID(21), BootID: fixtureID(22)}
	claim, err := store.Bootstrap(ctx, vm, source)
	if err != nil {
		t.Fatal(err)
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		t.Fatal(err)
	}
	move := Handoff{ID: fixtureID(23), Previous: claim, Destination: NodeBoot{NodeID: fixtureID(24), BootID: strings.TrimSpace(string(boot))}}
	const (
		systemPath = "/redfish/v1/Systems/System.Embedded.1"
		actionPath = systemPath + "/Actions/ComputerSystem.Reset"
	)
	systemID := fixtureID(26)
	const (
		wrongUUID = iota
		wrongPolicy
		redirect
		wrongAction
		unconfirmed
		success
	)
	var scenario, postCount, offSamples, redirectCount atomic.Int64
	trap := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirectCount.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer trap.Close()
	simulator := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "fence-operator" || pass != "disposable Redfish password" {
			t.Error("the Redfish request did not use the target's configured credentials")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mode := scenario.Load()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == actionPath:
			postCount.Add(1)
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 1 || body["ResetType"] != "ForceOff" {
				t.Error("unexpected Redfish reset request")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			current, err := store.Observe(r.Context(), vm)
			if err != nil || current.Claim != claim || current.Pending == nil || *current.Pending != move {
				t.Error("the power operation escaped the reserved handoff", err)
				w.WriteHeader(http.StatusConflict)
				return
			}
			w.WriteHeader(http.StatusAccepted)
		case r.Method == http.MethodGet && r.URL.Path == systemPath:
			status := redfishSystem{
				Path: systemPath, UUID: strings.ToUpper(systemID), SystemType: "Physical",
				PowerState: "On", PowerRestorePolicy: "AlwaysOff",
				Actions: map[string]redfishResetAction{
					"#ComputerSystem.Reset": {Target: actionPath, ResetValues: []string{"ForceOff", "GracefulShutdown"}},
				},
			}
			switch mode {
			case wrongUUID:
				status.UUID = fixtureID(27)
			case wrongPolicy:
				status.PowerRestorePolicy = "AlwaysOn"
			case redirect:
				http.Redirect(w, r, trap.URL+systemPath, http.StatusTemporaryRedirect)
				return
			case wrongAction:
				status.Actions["#ComputerSystem.Reset"] = redfishResetAction{Target: trap.URL + actionPath}
			case success:
				if postCount.Load() == 2 {
					status.PowerState = "Off"
					offSamples.Add(1)
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(status)
		default:
			t.Error("unexpected Redfish route", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer simulator.Close()
	fencing := t.TempDir()
	if err := os.Chmod(fencing, 0700); err != nil {
		t.Fatal(err)
	}
	config := redfishTarget{
		ClusterID: vm.ClusterID, Origin: simulator.URL, SystemPath: systemPath,
		SystemUUID: systemID, Username: "fence-operator",
	}
	record, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		".json": record, "-password": []byte("disposable Redfish password\n"),
		"-ca.pem": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: simulator.Certificate().Raw}),
	}
	for suffix, contents := range files {
		if err := os.WriteFile(filepath.Join(fencing, source.NodeID+suffix), contents, 0600); err != nil {
			t.Fatal(err)
		}
	}
	passwordPath := filepath.Join(fencing, source.NodeID+"-password")
	if err := os.Chmod(passwordPath, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := TransferRedfishClaim(ctx, authority, fencing, move); !errors.Is(err, ErrOwnershipConfiguration) {
		t.Fatalf("read a password that was not private: %v", err)
	}
	if err := os.Chmod(passwordPath, 0600); err != nil {
		t.Fatal(err)
	}
	current, err := store.Observe(ctx, vm)
	if err != nil || current.Pending != nil {
		t.Fatalf("invalid configuration reserved ownership: %+v, %v", current, err)
	}
	for _, mode := range []int64{wrongUUID, wrongPolicy, redirect, wrongAction} {
		scenario.Store(mode)
		if _, err := TransferRedfishClaim(ctx, authority, fencing, move); !errors.Is(err, ErrFencingUnconfirmed) {
			t.Fatalf("uncertain Redfish target %d was allowed: %v", mode, err)
		}
	}
	if postCount.Load() != 0 || redirectCount.Load() != 0 {
		t.Fatal("sent a reset or followed a redirect for an unconfirmed target")
	}
	scenario.Store(unconfirmed)
	bounded, cancel := context.WithTimeout(ctx, 1400*time.Millisecond)
	_, err = TransferRedfishClaim(bounded, authority, fencing, move)
	cancel()
	if !errors.Is(err, ErrFencingUnconfirmed) || postCount.Load() != 1 {
		t.Fatalf("reset acceptance without power off returned %v after %d resets", err, postCount.Load())
	}
	if err := store.Authorize(ctx, claim); !errors.Is(err, ErrOwnershipInHandoff) {
		t.Fatalf("previous owner was authorized during fencing: %v", err)
	}
	if err := store.Authorize(ctx, move.nextClaim()); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("next owner was authorized during fencing: %v", err)
	}
	scenario.Store(success)
	var got Claim
	if compute := os.Getenv("BBHYPER_TEST_CLUSTER_COMPUTE"); compute != "" {
		got = runRedfishHandoffCommand(t, compute, authority, fencing, move)
	} else {
		got, err = TransferRedfishClaim(ctx, authority, fencing, move)
		if err != nil {
			t.Fatal(err)
		}
	}
	if got != move.nextClaim() || postCount.Load() != 2 || offSamples.Load() < 2 {
		t.Fatalf("confirmed Redfish handoff = %+v, resets %d, off samples %d", got, postCount.Load(), offSamples.Load())
	}
	if err := store.Authorize(ctx, got); err != nil {
		t.Fatal(err)
	}
	if err := store.Authorize(ctx, claim); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("previous boot was authorized after fencing: %v", err)
	}
	got, err = TransferRedfishClaim(ctx, authority, filepath.Join(fencing, "missing"), move)
	if err != nil || got != move.nextClaim() || postCount.Load() != 2 {
		t.Fatalf("replayed handoff = %+v, %v, resets %d", got, err, postCount.Load())
	}
}

func runRedfishHandoffCommand(t *testing.T, compute, authority, fencing string, move Handoff) Claim {
	t.Helper()
	const setup = `set -eu
destination=$1
authority=$2
fencing=$3
binary=$4
shift 4
mount -t tmpfs -o mode=0755 tmpfs /etc
mkdir -p /etc/bbhyper-agent
install -d -m 0700 /etc/bbhyper/{ownership,fencing}
install -m 0600 "$authority"/* /etc/bbhyper/ownership/
install -m 0600 "$fencing"/* /etc/bbhyper/fencing/
printf '%s\n' "$destination" > /etc/bbhyper-agent/agent-id
if "$binary" vm-ownership-handoff "$@" > /dev/null 2>&1; then
    echo 'handoff without confirmation succeeded' >&2
    exit 1
fi
exec "$binary" vm-ownership-handoff "$@" --confirm-power-off
`
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "unshare", "--mount", "--propagation", "private", "bash", "-c",
		setup, "fencing", move.Destination.NodeID, authority, fencing, compute,
		"--cluster", move.Previous.VM.ClusterID, "--vm", move.Previous.VM.ID, "--handoff", move.ID,
		"--previous-node", move.Previous.Owner.NodeID, "--previous-boot", move.Previous.Owner.BootID,
		"--previous-generation", strconv.FormatUint(move.Previous.Generation, 10)).CombinedOutput()
	if err != nil {
		t.Fatalf("Redfish handoff command: %v\n%s", err, output)
	}
	var claim Claim
	if err := json.Unmarshal(output, &claim); err != nil {
		t.Fatalf("decode Redfish handoff claim: %v\n%s", err, output)
	}
	return claim
}
