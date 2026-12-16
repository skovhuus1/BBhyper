package compute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"testing"

	"virtualization-platform/backup-engine"
)

func checkLiveLocalQCOW2Replica(t *testing.T, ctx context.Context, vm Definition, dataDiskID, destination string, write func(byte)) {
	t.Helper()
	const tool = "/usr/lib/bbhyper/bbhyper-compute"
	replicaID := NewID()
	scratch := t.TempDir()
	run := func(name string, args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(ctx, name, args...)
		out, err := cmd.Output()
		if err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				t.Fatalf("%s %v: %v: %s", name, args, err, exit.Stderr)
			}
			t.Fatalf("%s %v: %v", name, args, err)
		}
		return out
	}
	call := func(action string, args ...string) []byte {
		t.Helper()
		return run(tool, append([]string{"local-qcow2-replica", action, "--vm", vm.ID,
			"--replica", replicaID, "--destination-store", destination}, args...)...)
	}
	transfer := func(operation string) LocalQCOW2ReplicaResult {
		t.Helper()
		var result LocalQCOW2ReplicaResult
		if err := json.Unmarshal(call("sync-live", "--operation", operation), &result); err != nil {
			t.Fatalf("decode live replica receipt: %v", err)
		}
		if result.Manifest.ID != operation || result.Manifest.VMID != vm.ID || result.Manifest.ChunkedDisk == nil {
			t.Fatal("live replication returned another operation")
		}
		return result
	}
	verify := func(result LocalQCOW2ReplicaResult, diskID string, expected byte) {
		t.Helper()
		path := filepath.Join(scratch, result.Manifest.ID+"-"+diskID+".qcow2")
		args := []string{"--operation", result.Manifest.ID, "--manifest-sha256", result.SHA256, "--output", path}
		if diskID != "" {
			args = append(args, "--disk", diskID)
		}
		call("restore", args...)
		run("qemu-io", "-r", "-f", "qcow2", "-c", fmt.Sprintf("read -P %d -l 1 4096 512", expected), path)
	}
	pid := string(run("systemctl", "show", "--property=MainPID", "--value", "bbhyper-vm@"+vm.ID+".service"))
	write(42)
	write(0x80 | 57)
	full := transfer(NewID())
	if full.Manifest.ChunkedDisk.Mode != backup.FullDiskBackup ||
		full.Manifest.ChunkedDataDisks[dataDiskID].Mode != backup.FullDiskBackup || full.ChunkSourceBytes != 2<<30 {
		t.Fatalf("initial live copy: system=%+v data=%+v read=%d",
			full.Manifest.ChunkedDisk, full.Manifest.ChunkedDataDisks[dataDiskID], full.ChunkSourceBytes)
	}
	write(0)
	write(0x80 | 83)
	delta := transfer(NewID())
	if delta.Manifest.ChunkedDisk.BasePointID != full.Manifest.ID ||
		delta.Manifest.ChunkedDataDisks[dataDiskID].BasePointID != full.Manifest.ID || delta.ChunkSourceBytes != 2*backup.DiskChunkBytes {
		t.Fatalf("incremental live copy: system=%+v data=%+v read=%d",
			delta.Manifest.ChunkedDisk, delta.Manifest.ChunkedDataDisks[dataDiskID], delta.ChunkSourceBytes)
	}
	write(13)
	write(0x80 | 19)
	verify(full, "", 42)
	verify(full, dataDiskID, 57)
	verify(delta, "", 0)
	verify(delta, dataDiskID, 83)
	reused := transfer(delta.Manifest.ID)
	if !reused.Reused || reused.SHA256 != delta.SHA256 || reused.ChunkSourceBytes != 0 {
		t.Fatal("replaying a live generation changed it")
	}
	store, _, err := backup.OpenLocalDiskReplica(ctx, destination, vm.ID, replicaID, false)
	if err != nil {
		t.Fatal(err)
	}
	ns, err := store.CheckpointNamespace()
	store.Close()
	if err != nil {
		t.Fatal(err)
	}
	err = withMonitor(ctx, SocketPath(vm.ID), func(m *qmp) error {
		data, err := m.attachedDataDisk(vm.DataDisks[0])
		if err != nil || data == nil {
			return errors.Join(errLiveReplicaUnconfirmed, err)
		}
		return removeLiveReplicaBitmap(m, data.Name, "bbh-live-cbt-"+ns+"-"+delta.Manifest.ID)
	})
	if err != nil {
		t.Fatal(err)
	}
	fallback := transfer(NewID())
	if fallback.Manifest.ChunkedDisk.BasePointID != delta.Manifest.ID ||
		fallback.Manifest.ChunkedDataDisks[dataDiskID].Mode != backup.FullDiskBackup ||
		fallback.ChunkSourceBytes != 1<<30+backup.DiskChunkBytes {
		t.Fatalf("fallback should scan only data disk fully: system=%+v data=%+v read=%d",
			fallback.Manifest.ChunkedDisk, fallback.Manifest.ChunkedDataDisks[dataDiskID], fallback.ChunkSourceBytes)
	}
	verify(fallback, "", 13)
	verify(fallback, dataDiskID, 19)
	// Exercise the scheduled backup entry point on the same live disk graph.
	store, _, err = backup.OpenLocalDiskReplica(ctx, destination, vm.ID, replicaID, false)
	if err != nil {
		t.Fatal(err)
	}
	current, err := Load(DefinitionsDir, vm.ID)
	if err != nil {
		t.Fatal(err)
	}
	input := backup.CreationRequest{VMID: vm.ID, RepositoryID: replicaID, Revision: current.Revision(), Live: true}
	write(24)
	write(0x80 | 72)
	point, err := createScheduledPoint(ctx, store, NewID(), input)
	if err != nil {
		store.Close()
		t.Fatal(err)
	}
	replay, err := createScheduledPoint(ctx, store, point.Manifest.ID, input)
	store.Close()
	if err != nil || !point.Manifest.LiveReplica || point.SHA256 != replay.SHA256 {
		t.Fatal("live plan replay", err)
	}
	write(13)
	write(0x80 | 19)
	verify(LocalQCOW2ReplicaResult{RecoveryPoint: point}, "", 24)
	verify(LocalQCOW2ReplicaResult{RecoveryPoint: point}, dataDiskID, 72)
	t.Log("verified tagged live backup of system and data disk while guest continued writing")
	if after := string(run("systemctl", "show", "--property=MainPID", "--value", "bbhyper-vm@"+vm.ID+".service")); pid == "0\n" || after != pid {
		t.Fatalf("live replication changed PID %q to %q", pid, after)
	}
	status, err := State(ctx, SocketPath(vm.ID))
	if err != nil || !status.Running {
		t.Fatalf("guest is no longer running after three generations: %+v %v", status, err)
	}
	t.Logf("live replicas matched both disks, including a zero overwrite; incremental copy read %d bytes", delta.ChunkSourceBytes)
}
