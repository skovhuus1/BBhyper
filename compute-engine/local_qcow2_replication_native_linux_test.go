package compute

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"virtualization-platform/backup-engine"
)

func checkLocalQCOW2Replica(t *testing.T, ctx context.Context, vm Definition, dataDiskID, source, destination string, diskPath func(string) string) {
	t.Helper()
	const tool = "/usr/lib/bbhyper/bbhyper-compute"
	replicaID := NewID()
	scratch := t.TempDir()
	run := func(name string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, name, args...)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s %v: %v: %s", name, args, err, stderr.String())
		}
		return string(out)
	}
	command := func(action, store string, args ...string) []string {
		return append([]string{"local-qcow2-replica", action, "--vm", vm.ID,
			"--replica", replicaID, "--destination-store", store}, args...)
	}
	reject := func(message string, args ...string) {
		t.Helper()
		out, err := exec.CommandContext(ctx, tool, args...).CombinedOutput()
		if err == nil || !strings.Contains(string(out), message) {
			t.Fatalf("wanted %q, got %v: %s", message, err, out)
		}
	}
	transfer := func(operation string) LocalQCOW2ReplicaResult {
		t.Helper()
		var result LocalQCOW2ReplicaResult
		out := run(tool, command("sync", destination, "--operation", operation)...)
		if err := json.Unmarshal([]byte(out), &result); err != nil {
			t.Fatalf("decode replication result: %v: %s", err, out)
		}
		if result.Manifest.ID != operation || result.Manifest.VMID != vm.ID {
			t.Fatalf("unexpected replica receipt: %+v", result.RecoveryPoint)
		}
		return result
	}
	restore := func(point LocalQCOW2ReplicaResult, diskID, label string) string {
		t.Helper()
		output := filepath.Join(scratch, label+".qcow2")
		args := command("restore", destination, "--operation", point.Manifest.ID, "--manifest-sha256", point.SHA256, "--output", output)
		if diskID != "" {
			args = append(args, "--disk", diskID)
		}
		run(tool, args...)
		return output
	}
	operation := NewID()
	reject(ErrReplicaSourceFilesystem.Error(), command("sync", source, "--operation", operation)...)
	first := transfer(operation)
	diskBytes := vm.SystemDiskBytes() + (vm.DataDisks[0].SizeGiB << 30)
	if first.ChunkSourceBytes != diskBytes || first.ChunkWrittenBytes == 0 ||
		first.Manifest.ChunkedDisk.Mode != backup.FullDiskBackup ||
		first.Manifest.ChunkedDataDisks[dataDiskID].Mode != backup.FullDiskBackup {
		t.Fatalf("first copy: system=%+v data=%+v read=%d written=%d",
			first.Manifest.ChunkedDisk, first.Manifest.ChunkedDataDisks[dataDiskID], first.ChunkSourceBytes, first.ChunkWrittenBytes)
	}
	run("qemu-io", "-f", "qcow2", "-c", "write -P 68 24M 64k", diskPath(""))
	run("qemu-io", "-f", "qcow2", "-c", "write -P 73 28M 64k", diskPath(dataDiskID))
	second := transfer(NewID())
	system, data := second.Manifest.ChunkedDisk, second.Manifest.ChunkedDataDisks[dataDiskID]
	if system.Mode != backup.IncrementalDiskBackup || system.BasePointID != first.Manifest.ID ||
		data.Mode != backup.IncrementalDiskBackup || data.BasePointID != first.Manifest.ID ||
		second.ChunkSourceBytes != 2*backup.DiskChunkBytes || second.ChunkWrittenBytes == 0 {
		t.Fatalf("second copy: system=%+v data=%+v read=%d written=%d", system, data, second.ChunkSourceBytes, second.ChunkWrittenBytes)
	}
	t.Logf("full copy read %d bytes; incremental read %d bytes and stored %d new compressed bytes",
		first.ChunkSourceBytes, second.ChunkSourceBytes, second.ChunkWrittenBytes)
	for _, diskID := range []string{"", dataDiskID} {
		target := restore(second, diskID, "verified-"+diskID)
		run(imageTool, "compare", "-f", "qcow2", "-F", "qcow2", diskPath(diskID), target)
	}
	previousData := restore(first, dataDiskID, "previous-data")
	run("qemu-io", "-f", "qcow2", "-c", "read -P 0 28M 64k", previousData)
	reused := transfer(second.Manifest.ID)
	if !reused.Reused || reused.SHA256 != second.SHA256 || reused.ChunkSourceBytes != 0 || reused.ChunkWrittenBytes != 0 {
		t.Fatalf("retry changed the published replica: reused=%v digest=%s read=%d written=%d",
			reused.Reused, reused.SHA256, reused.ChunkSourceBytes, reused.ChunkWrittenBytes)
	}

	repository, _, err := backup.OpenLocalDiskReplica(ctx, destination, vm.ID, replicaID, false)
	if err != nil {
		t.Fatal(err)
	}
	namespace, err := repository.CheckpointNamespace()
	repository.Close()
	if err != nil {
		t.Fatal(err)
	}
	run(imageTool, "bitmap", "--remove", diskPath(dataDiskID), "bbh-cbt-"+namespace+"-"+second.Manifest.ID)
	run("qemu-io", "-f", "qcow2", "-c", "write -P 79 32M 64k", diskPath(dataDiskID))
	third := transfer(NewID())
	if third.Manifest.ChunkedDataDisks[dataDiskID].Mode != backup.FullDiskBackup ||
		third.Manifest.ChunkedDisk.Mode != backup.IncrementalDiskBackup ||
		third.Manifest.ChunkedDisk.BasePointID != second.Manifest.ID ||
		third.ChunkSourceBytes != vm.DataDisks[0].SizeGiB<<30 {
		t.Fatalf("fallback copy: system=%+v data=%+v read=%d",
			third.Manifest.ChunkedDisk, third.Manifest.ChunkedDataDisks[dataDiskID], third.ChunkSourceBytes)
	}
	run(imageTool, "compare", "-f", "qcow2", "-F", "qcow2", diskPath(dataDiskID), restore(third, dataDiskID, "full-fallback"))
	reject(backup.ErrIntegrity.Error(), command("restore", destination, "--operation", third.Manifest.ID,
		"--manifest-sha256", first.SHA256, "--output", filepath.Join(scratch, "wrong.qcow2"))...)

	var points []backup.RecoveryPoint
	out := run(tool, command("points", destination)...)
	if err := json.Unmarshal([]byte(out), &points); err != nil || len(points) != 3 {
		t.Fatalf("list all three immutable generations: %v: %s", err, out)
	}
}
