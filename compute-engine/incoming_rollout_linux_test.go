package compute

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"virtualization-platform/network-engine"

	"virtualization-platform/cluster-engine"
)

// The systemd unit belongs to the destination. The source runs the same
// machine under a separate monitor on this runner, so observe its actual
// process exit instead of inspecting the destination's service name.
type exitedRolloutSource struct {
	rolloutFence
	exited bool
}

func (f exitedRolloutSource) Fence(_ context.Context, m cluster.Handoff) (cluster.FenceProof, error) {
	if !f.exited || m != f.r.Move {
		return cluster.FenceProof{}, ErrPowerState
	}
	if err := lockRolloutWriter(f.disk, true); err != nil {
		return cluster.FenceProof{}, err
	}
	if err := f.disk.Sync(); err != nil {
		return cluster.FenceProof{}, err
	}
	if proof, err := rolloutChallenge(f.disk, m.ID, m.Previous.Generation+1, false); err != nil || proof != f.r.Challenge {
		return cluster.FenceProof{}, ErrFailoverStorage
	}
	return cluster.FenceProof{Handoff: m, Evidence: f.r.evidence()}, nil
}

func TestNativeIncomingRollout(t *testing.T) {
	raw := os.Getenv("BBHYPER_TEST_INCOMING_ROLLOUT")
	if raw == "" || os.Getenv("BBHYPER_TEST_ZFS_FAILOVER") != "1" {
		t.Skip("requires disposable quorum and VM service fixture")
	}
	var r RolloutMove
	if json.Unmarshal([]byte(raw), &r) != nil || !r.Valid() || !r.Live || r.VM.ID != "00000000-0000-4000-8000-000000000072" {
		t.Fatal("unexpected fixture")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 42*time.Second)
	defer cancel()
	vm, err := Load(DefinitionsDir, r.VM.ID)
	if err != nil || vm.Ownership != r.Move.Previous || vm.Name != "Rolling update" || rolloutRevision(vm) != r.Revision {
		t.Fatal("fixture changed", err)
	}
	dir, err := os.MkdirTemp("/tmp", "bbh-src-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	source := filepath.Join(dir, "source.sock")
	disk := SystemDiskPath(vm.ID)
	accel := "tcg"
	if dev, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0); err == nil {
		_ = dev.Close()
		accel = "kvm"
	}
	args, err := qemuArguments(vm, disk, source, "", accel)
	if err != nil {
		t.Fatal(err)
	}
	if r.DestinationCluster != "" {
		// On one test kernel the two hosts cannot both use the same TAP name.
		// Keep the MAC and PCI layout unchanged and give the source a private TAP.
		const tap = "bbh-fixture-src"
		run := func(name string, args ...string) {
			if out, e := exec.CommandContext(ctx, name, args...).CombinedOutput(); e != nil {
				t.Fatal(e, string(out))
			}
		}
		run("ip", "tuntap", "add", "dev", tap, "mode", "tap")
		defer exec.Command("ip", "link", "del", tap).Run()
		run("ip", "link", "set", tap, "up")
		run("ovs-vsctl", "add-port", network.Switch, tap, "tag=1")
		defer exec.Command("ovs-vsctl", "del-port", network.Switch, tap).Run()
		found := false
		for i, s := range args {
			args[i] = strings.Replace(s, "ifname="+network.TapName(network.VMPortID(vm.ID, 0))+",", "ifname="+tap+",", 1)
			found = found || args[i] != s
		}
		if !found {
			t.Fatal("no source network adapter")
		}
	}
	cmd, err := startQEMU(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	}()
	for {
		if state, err := State(ctx, source); err == nil && state.Running {
			break
		}
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(40 * time.Millisecond)
	}
	call := func(phase string) RolloutMove {
		t.Helper()
		q := r
		q.Phase = phase
		result, err := ControlRolloutMove(ctx, q)
		if err != nil || !q.Matches(result) {
			t.Fatalf("phase %s: %v", phase, err)
		}
		return result
	}
	release, err := serveRolloutWriter(source, disk, vm.ID, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if call("standby").Received {
		t.Fatal("no state has been sent yet")
	}
	if err = claimLiveWriter(ctx, source, disk, vm.ID); err != nil {
		t.Fatal(err)
	}
	pipe, writer := io.Pipe()
	defer pipe.Close()
	done := make(chan error, 1)
	go func() {
		stream := r
		stream.Phase = "stream"
		err := StreamRollout(ctx, stream, pipe, nil)
		_ = pipe.CloseWithError(err)
		done <- err
	}()
	err = copyMigration(ctx, source, nil, writer)
	_ = writer.CloseWithError(err)
	if incoming := <-done; incoming != nil || err != nil {
		t.Fatalf("live stream: %v / %v", err, incoming)
	}
	if !call("standby").Received {
		t.Fatal("missing paused destination receipt")
	}
	if _, err = ChangePower(ctx, vm.ID, PowerResume); err == nil {
		t.Fatal("resumed before quorum handoff")
	}
	if err = withMonitor(ctx, source, func(m *qmp) error { return m.call("quit", nil) }); err != nil {
		t.Fatal(err)
	}
	if err = cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	release()
	file, err := os.OpenFile(disk, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	authority, _, e := vmAuthority(vm)
	if e != nil {
		t.Fatal(e)
	}
	if r.DestinationCluster != "" && authority == ownershipDirectory {
		t.Fatal("missing delegated home authority")
	}
	err = cluster.TransferForUpdate(ctx, authority, r.Move.Previous.Owner, r.Move, exitedRolloutSource{rolloutFence{r, file}, cmd.ProcessState.Exited()})
	_ = file.Close()
	if err != nil {
		t.Fatal(err)
	}
	call("activate")
	call("activate")
	call("verify")
	current, err := Load(DefinitionsDir, vm.ID)
	if err != nil || current.Incoming.Live || current.Ownership.Owner != r.Move.Destination || current.RolloutDisk != r.Challenge {
		t.Fatal("missing destination ownership", err)
	}
	if r.DestinationCluster != "" {
		if err := CheckVMOwnership(ctx, current); err != nil {
			t.Fatal(err)
		}
		if _, err := cluster.ObserveHostVMOwnership(ctx, ownershipDirectory, r.VM); err == nil {
			t.Fatal("foreign VM authorized by local cluster")
		}
		port := network.VMPort{VLAN: 28, Generation: network.GroupRevision("federation-28")}
		if current.NetworkVLAN != port.VLAN || current.NetworkGeneration != port.Generation {
			t.Fatal("wrong local mapping")
		}
		if err := network.EnsureLiveVMPortLocked(ctx, vm.ID, port, false); err != nil {
			t.Fatal("destination TAP", err)
		}
		t.Log("BBHYPER_CROSS_CLUSTER_PORT_OK")
		t.Log("BBHYPER_CROSS_CLUSTER_LIVE_OK")
	}
	t.Log("BBHYPER_LIVE_QUORUM_OK")
}
