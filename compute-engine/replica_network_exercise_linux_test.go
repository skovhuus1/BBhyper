package compute

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"virtualization-platform/backup-engine"
)

func TestReplicaExerciseSegmentIsolation(t *testing.T) {
	dir, err := os.MkdirTemp("", "bbh-nets-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	segment := func(name string, count int) []*net.UnixConn {
		t.Helper()
		switcher, err := newRecoveryExerciseSegment(filepath.Join(dir, name), count)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(switcher.Close)
		var clients []*net.UnixConn
		for range count {
			client, err := net.DialUnix("unix", nil, switcher.listener.Addr().(*net.UnixAddr))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = client.Close() })
			clients = append(clients, client)
		}
		for deadline := time.Now().Add(time.Second); ; time.Sleep(time.Millisecond) {
			switcher.mu.Lock()
			connected := len(switcher.ports)
			switcher.mu.Unlock()
			if connected == count {
				return clients
			}
			if time.Now().After(deadline) {
				t.Fatal("the test did not connect every switch port")
			}
		}
	}
	first := segment("first", 2)
	second := segment("second", 1)
	frame := binary.BigEndian.AppendUint32(nil, 14)
	frame = append(frame, []byte{255, 255, 255, 255, 255, 255, 2, 0, 0, 0, 0, 1, 8, 0}...)
	if _, err := first[0].Write(frame); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, len(frame))
	if err := first[1].SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(first[1], buffer); err != nil || !bytes.Equal(buffer, frame) {
		t.Fatalf("the segment did not deliver the Ethernet broadcast: %x, %v", buffer, err)
	}
	if err := second[0].SetReadDeadline(time.Now().Add(150 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if count, err := second[0].Read(buffer); count != 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("another segment received the broadcast: %d bytes, %v", count, err)
	}
}

func TestNativeReplicaNetworkExercise(t *testing.T) {
	fixture := os.Getenv("BBHYPER_TEST_RESTORE_GUEST")
	if os.Getenv("BBHYPER_TEST_CHECK_BACKUP_DISPOSABLE") != "1" || fixture == "" || os.Geteuid() != 0 {
		t.Skip("requires a disposable BBHyper node with KVM, a loop device and a restore guest")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 11*time.Minute)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	storeID, mount := nativeExerciseStore(t, ctx)

	first, firstPoint := createExerciseReplica(t, ctx, storeID, fixture, "192.0.2.21/24")
	second, secondPoint := createExerciseReplica(t, ctx, storeID, fixture, "192.0.2.22/24")
	second.DependsOn = []string{first.VMID}
	second.Application = "/bin/sh"
	second.Arguments = []string{"-ec", "/bin/busybox ping -c 1 -W 2 192.0.2.21; ! /bin/busybox ping -c 1 -W 1 198.51.100.1"}
	request := backup.ReplicaNetworkExerciseRequest{VMs: []backup.ReplicaNetworkExerciseVM{first, second}}
	await := func(id string, input backup.ReplicaNetworkExerciseRequest) backup.ReplicaNetworkExerciseStatus {
		t.Helper()
		payload, err := json.Marshal(input)
		must(err)
		unit := replicaNetworkExerciseUnit + id + ".service"
		t.Cleanup(func() {
			_ = exec.Command("systemctl", "stop", unit).Run()
			_ = os.RemoveAll(filepath.Join(replicaNetworkExerciseJobs, id))
		})
		for {
			cmd := exec.CommandContext(ctx, "/usr/lib/bbhyper/bbhyper-compute", "replica-network-exercise", id)
			cmd.Stdin = bytes.NewReader(payload)
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("exercise %s: %v: %s", id, err, output)
			}
			var status backup.ReplicaNetworkExerciseStatus
			must(json.Unmarshal(output, &status))
			if !status.Valid(input) {
				t.Fatalf("exercise returned an invalid status: %s", output)
			}
			if status.State != "pending" {
				t.Logf("exercise %s: %s", id, output)
				return status
			}
			select {
			case <-ctx.Done():
				logs, _ := exec.Command("journalctl", "--no-pager", "-u", unit).CombinedOutput()
				t.Fatalf("exercise remained pending: %v\n%s", ctx.Err(), logs)
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
	bad := backup.ReplicaNetworkExerciseRequest{VMs: slices.Clone(request.VMs)}
	bad.VMs[0].ManifestSHA256 = strings.Repeat("0", 64)
	rejected := await(NewID(), bad)
	if rejected.State != "failed" || rejected.Steps[0].ErrorCode != "backup_catalog_integrity" ||
		rejected.Steps[1].State != "skipped" || rejected.ActualRTOSeconds != nil || !rejected.CleanupCompleted {
		t.Fatalf("the exercise booted guests from an unverified dependency or reported them ready: %+v", rejected)
	}
	id := NewID()
	interrupted := filepath.Join(mount, ".bbhyper-replica-exercises", "run-"+id+"-0")
	must(os.Mkdir(interrupted, 0700))
	must(os.WriteFile(filepath.Join(interrupted, "interrupted-disk"), []byte("scratch"), 0600))
	pass := await(id, request)
	if pass.State != "completed" || pass.ActualRPOSeconds == nil || *pass.ActualRPOSeconds < 75 ||
		pass.ActualRTOSeconds == nil || *pass.ActualRTOSeconds == 0 || !pass.CleanupCompleted {
		t.Fatalf("the exercise did not verify both guests and record recovery time: %+v", pass)
	}
	firstReport, secondReport := pass.Steps[0].Result.Report, pass.Steps[1].Result.Report
	if !pass.Steps[0].AddressVerified || !pass.Steps[1].AddressVerified || firstReport.ReadyAt.After(secondReport.StartedAt) ||
		firstReport.TestVMID == first.VMID || secondReport.TestVMID == second.VMID ||
		!firstReport.GuestAgentVerified || !secondReport.GuestAgentVerified || secondReport.ApplicationHealthStatus != "passed" {
		t.Fatalf("the dependent guest did not verify connectivity after the first guest's readiness: %+v, %+v", firstReport, secondReport)
	}
	if replay := await(id, request); !reflect.DeepEqual(pass, replay) {
		t.Fatalf("the exercise replay changed the report: %+v", replay)
	}
	if _, err := DispatchReplicaNetworkExercise(ctx, id, bad); !errors.Is(err, ErrBackupJobConflict) {
		t.Fatalf("a changed manifest reused the exercise id: %v", err)
	}
	for _, report := range []*backup.RestoreReport{firstReport, secondReport} {
		if _, err := Load(DefinitionsDir, report.TestVMID); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("an exercise guest appeared in inventory: %v", err)
		}
	}
	if paths, err := filepath.Glob(filepath.Join(mount, ".bbhyper-replica-exercises", "run-*")); err != nil || len(paths) != 0 {
		t.Fatalf("the exercise left temporary VM disks: %v, %v", paths, err)
	}
	must(firstPoint.Verify(ctx))
	must(secondPoint.Verify(ctx))
	t.Logf("verified dependent guests on an isolated network: RPO %ds, RTO %ds", *pass.ActualRPOSeconds, *pass.ActualRTOSeconds)
}

func nativeExerciseStore(t *testing.T, ctx context.Context) (string, string) {
	t.Helper()
	run := func(executable string, args ...string) {
		t.Helper()
		if output, err := exec.CommandContext(ctx, executable, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v: %s", executable, args, err, output)
		}
	}
	mount := "/mnt/bbhyper-backup-volumes/test-recovery-" + NewID()
	if err := os.Mkdir(mount, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(mount) })
	image := filepath.Join(t.TempDir(), "destination.img")
	run("truncate", "-s", "2G", image)
	run("mkfs.ext4", "-F", "-q", image)
	run("mount", "-o", "loop", image, mount)
	t.Cleanup(func() {
		if output, err := exec.Command("umount", mount).CombinedOutput(); err != nil {
			t.Errorf("unmount replica store: %v: %s", err, output)
		}
	})
	choices, err := backup.VMDataStoreChoices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, store := range choices {
		if store.Name == filepath.Base(mount) {
			return store.ID, mount
		}
	}
	t.Fatal("the test datastore is missing")
	return "", ""
}

func createExerciseReplica(t *testing.T, ctx context.Context, store, fixture, address string) (backup.ReplicaNetworkExerciseVM, *backup.Point) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	original := recoveryTestPointWithDefinition(t, t.TempDir(), fixture, func(vm *Definition) {
		vm.NetworkVLAN = 17
		vm.NetworkGeneration = strings.Repeat("a", 64)
		must(vm.Validate())
	})
	request := backup.ReplicaRestoreCheckRequest{
		VMID: original.Manifest.VMID, StoreID: store, ReplicaID: NewID(), PointID: NewID(),
		RestoreCheckSettings: backup.RestoreCheckSettings{TimeoutSeconds: 285},
	}
	repository, _, err := backup.OpenLocalDiskReplica(ctx, store, request.VMID, request.ReplicaID, true)
	must(err)
	t.Cleanup(repository.Close)
	file, err := os.Open(fixture)
	must(err)
	defer file.Close()
	manifest := original.Manifest
	manifest.ID, manifest.Version, manifest.CreatedAt = request.PointID, backup.ChunkedVersion, time.Now().UTC().Add(-75*time.Second)
	stage, err := repository.Begin(request.PointID)
	must(err)
	defer stage.Close()
	entry, err := stage.WriteChunkedDisk(ctx, manifest.VMID, manifest.VirtualBytes, file, nil, nil)
	must(err)
	manifest.Files = []backup.File{entry}
	manifest.ChunkedDisk = &backup.ChunkedDisk{Mode: backup.FullDiskBackup, StoredBytes: stage.ChunkedDiskStoredBytes()}
	_, err = stage.Seal(manifest)
	must(err)
	must(stage.Publish())
	point, err := repository.OpenPoint(request.PointID)
	must(err)
	t.Cleanup(point.Close)
	request.ManifestSHA256 = point.SHA256
	return backup.ReplicaNetworkExerciseVM{
		ReplicaRestoreCheckRequest: request,
		ReplicaExerciseNetwork:     backup.ReplicaExerciseNetwork{Segment: "service-test", IPv4: address, ConfigureIPv4: true},
	}, point
}
