package compute

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"virtualization-platform/backup-engine"
)

func TestNativeReplicaRestoreCheck(t *testing.T) {
	guest := os.Getenv("BBHYPER_TEST_RESTORE_GUEST")
	if os.Getenv("BBHYPER_TEST_CHECK_BACKUP_DISPOSABLE") != "1" || guest == "" || os.Geteuid() != 0 {
		t.Skip("requires a disposable BBHyper node with KVM, a loop device and a restore guest")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	run := func(executable string, args ...string) []byte {
		t.Helper()
		data, err := exec.CommandContext(ctx, executable, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v: %s", executable, args, err, data)
		}
		return data
	}
	scratch := t.TempDir()
	image := filepath.Join(scratch, "destination.img")
	mount := "/mnt/bbhyper-backup-volumes/test-recovery-" + NewID()
	must(os.Mkdir(mount, 0700))
	t.Cleanup(func() { _ = os.Remove(mount) })
	run("truncate", "-s", "2G", image)
	run("mkfs.ext4", "-F", "-q", image)
	run("mount", "-o", "loop", image, mount)
	t.Cleanup(func() {
		if out, err := exec.Command("umount", mount).CombinedOutput(); err != nil {
			t.Errorf("unmount recovery store: %v: %s", err, out)
		}
	})
	choices, err := backup.VMDataStoreChoices(ctx)
	must(err)
	request := backup.ReplicaRestoreCheckRequest{ReplicaID: NewID(), PointID: NewID(),
		RestoreCheckSettings: backup.RestoreCheckSettings{
			TimeoutSeconds: 240, Application: "/bin/sh",
			Arguments: []string{"-ec", "set -- /sys/class/net/*; test \"$#\" = 1; test \"${1##*/}\" = lo"},
		},
	}
	for _, store := range choices {
		if store.Name == filepath.Base(mount) {
			request.StoreID = store.ID
			break
		}
	}
	original := recoveryTestPointWithDefinition(t, scratch, guest, func(vm *Definition) {
		vm.NetworkVLAN = 17
		vm.NetworkGeneration = strings.Repeat("a", 64)
		must(vm.Validate())
	})
	request.VMID = original.Manifest.VMID
	repository, _, err := backup.OpenLocalDiskReplica(ctx, request.StoreID, request.VMID, request.ReplicaID, true)
	must(err)
	defer repository.Close()
	file, err := os.Open(guest)
	must(err)
	defer file.Close()
	manifest := original.Manifest
	manifest.ID, manifest.Version, manifest.CreatedAt = request.PointID, backup.ChunkedVersion, time.Now().UTC().Add(-75*time.Second)
	stage, err := repository.Begin(request.PointID)
	must(err)
	entry, err := stage.WriteChunkedDisk(ctx, manifest.VMID, manifest.VirtualBytes, file, nil, nil)
	must(err)
	manifest.Files = []backup.File{entry}
	manifest.ChunkedDisk = &backup.ChunkedDisk{Mode: backup.FullDiskBackup, StoredBytes: stage.ChunkedDiskStoredBytes()}
	_, err = stage.Seal(manifest)
	must(err)
	must(stage.Publish())
	stage.Close()
	point, err := repository.OpenPoint(request.PointID)
	must(err)
	defer point.Close()
	request.ManifestSHA256 = point.SHA256

	const computeCLI = "/usr/lib/bbhyper/bbhyper-compute"
	await := func(id string, input backup.ReplicaRestoreCheckRequest) backup.ReplicaRestoreCheckStatus {
		t.Helper()
		args := []string{"local-qcow2-replica", "check", "--vm", input.VMID, "--replica", input.ReplicaID,
			"--destination-store", input.StoreID, "--operation", input.PointID, "--manifest-sha256", input.ManifestSHA256,
			"--check-id", id, "--timeout", strconv.Itoa(int(input.TimeoutSeconds)), "--application", input.Application}
		for _, argument := range input.Arguments {
			args = append(args, "--argument", argument)
		}
		t.Cleanup(func() {
			_ = exec.Command("systemctl", "stop", replicaRestoreCheckUnit+id+".service").Run()
			_ = os.RemoveAll(filepath.Join(replicaRestoreCheckJobs, id))
		})
		for {
			var status backup.ReplicaRestoreCheckStatus
			must(json.Unmarshal(run(computeCLI, args...), &status))
			if !status.Valid(id, input) {
				t.Fatalf("invalid replica check status: %+v", status)
			}
			if status.State != "pending" {
				return status
			}
			select {
			case <-ctx.Done():
				data, _ := exec.Command("journalctl", "--no-pager", "-u", replicaRestoreCheckUnit+id+".service").CombinedOutput()
				t.Fatalf("exercise remained pending: %v\n%s", ctx.Err(), data)
			case <-time.After(150 * time.Millisecond):
			}
		}
	}
	bad := request
	bad.ManifestSHA256 = strings.Repeat("0", 64)
	if status := await(NewID(), bad); status.Report != nil || status.ErrorCode != "backup_catalog_integrity" {
		t.Fatalf("the exercise accepted an unconfirmed manifest: %+v", status)
	}
	id := NewID()
	pass := await(id, request)
	if pass.State != "completed" || pass.Report.TestVMID == request.VMID || pass.ActualRPOSeconds == nil ||
		*pass.ActualRPOSeconds < 75 || pass.ActualRTOSeconds == nil || *pass.ActualRTOSeconds > int64(request.TimeoutSeconds)+15 ||
		pass.Report.ApplicationHealthStatus != "passed" || !pass.Report.CleanupCompleted {
		t.Fatalf("exercise did not verify boot, isolation and health: %+v, report %+v", pass, pass.Report)
	}
	if replay := await(id, request); !reflect.DeepEqual(pass, replay) {
		t.Fatalf("replayed exercise changed the durable report: %+v", replay)
	}
	failed := request
	failed.TimeoutSeconds = 1
	failed.Application, failed.Arguments = "/bin/busybox", []string{"sleep", "5"}
	if _, err := DispatchReplicaRestoreCheck(ctx, id, failed); !errors.Is(err, ErrBackupJobConflict) {
		t.Fatalf("changed health check reused the exercise id: %v", err)
	}
	if result := await(NewID(), failed); result.Report == nil ||
		(result.ErrorCode != "backup_check_timeout" && result.ErrorCode != "backup_check_application_failed") ||
		result.ActualRTOSeconds != nil || !result.Report.CleanupCompleted {
		t.Fatalf("an exercise without verified readiness was measured as recovered: %+v, report %+v", result, result.Report)
	}
	_, err = Load(DefinitionsDir, pass.Report.TestVMID)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the exercise VM was registered in inventory: %v", err)
	}
	_, err = os.Stat(filepath.Join(mount, ".bbhyper-replica-exercises", "run-"+id))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the exercise left a restored disk behind: %v", err)
	}
	must(point.Verify(ctx))
	t.Logf("verified isolated replica exercise: RPO %ds, RTO %ds", *pass.ActualRPOSeconds, *pass.ActualRTOSeconds)
}
