package compute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"virtualization-platform/backup-engine"
	"virtualization-platform/network-engine"
)

const replicaNetworkExerciseUnit = "bbhyper-replica-exercise@"
const replicaNetworkExerciseJobs = DefinitionsDir + "/.replica-network-exercises"
const replicaExerciseHostLock = "/run/bbh-replica-exercise-lock"

func VMReplicaNetworkExerciseReady() bool {
	return VMBackupCheckReady() && runtimeFile("/etc/systemd/system/"+replicaNetworkExerciseUnit+".service") == nil
}

func DispatchReplicaNetworkExercise(ctx context.Context, id string, input backup.ReplicaNetworkExerciseRequest) (backup.ReplicaNetworkExerciseStatus, error) {
	input.VMs = slices.Clone(input.VMs)
	for i := range input.VMs {
		if len(input.VMs[i].Arguments) == 0 {
			input.VMs[i].Arguments = nil
		}
		if len(input.VMs[i].DependsOn) == 0 {
			input.VMs[i].DependsOn = nil
		}
	}
	if !input.Valid() {
		return backup.ReplicaNetworkExerciseStatus{}, ErrBackupJobConflict
	}
	record, err := json.Marshal(input)
	if err != nil || len(record) >= backup.ReplicaNetworkExerciseRecordLimit {
		return backup.ReplicaNetworkExerciseStatus{}, ErrBackupJobConflict
	}
	pending := backup.ReplicaNetworkExerciseStatus{State: "pending"}
	return dispatchBackupJobLimit(ctx, replicaNetworkExerciseJobs, replicaNetworkExerciseUnit, id, input, pending,
		func(status backup.ReplicaNetworkExerciseStatus) bool {
			return status.State != "pending" && status.Valid(input)
		}, backup.ReplicaNetworkExerciseRecordLimit)
}

func RunReplicaNetworkExercise(ctx context.Context, id string) error {
	return runBackupJobLimit(ctx, replicaNetworkExerciseJobs, id, backup.ReplicaNetworkExerciseRequest.Valid,
		func(input backup.ReplicaNetworkExerciseRequest, status backup.ReplicaNetworkExerciseStatus) bool {
			return status.State != "pending" && status.Valid(input)
		}, func(input backup.ReplicaNetworkExerciseRequest) (backup.ReplicaNetworkExerciseStatus, error) {
			return exerciseReplicasOnIsolatedNetworks(ctx, id, input)
		}, backup.ReplicaNetworkExerciseRecordLimit)
}

type replicaExerciseVM struct {
	guest *restoredTestGuest
	work  string
}

func exerciseReplicasOnIsolatedNetworks(ctx context.Context, id string, input backup.ReplicaNetworkExerciseRequest) (backup.ReplicaNetworkExerciseStatus, error) {
	status := backup.ReplicaNetworkExerciseStatus{State: "failed", StartedAt: time.Now().UTC(), CleanupCompleted: true}
	unavailable := func() (backup.ReplicaNetworkExerciseStatus, error) {
		status.ErrorCode, status.FinishedAt = "backup_check_unavailable", time.Now().UTC()
		return status, nil
	}
	runtime := filepath.Join("/run", "bbh-exercise-"+id)
	if !VMReplicaNetworkExerciseReady() || !trustedImportDir(runtime) {
		return unavailable()
	}
	host, err := lockRestoreCheckDirectory(replicaExerciseHostLock)
	if err != nil {
		return unavailable()
	}
	defer host.Close()
	lease, err := backup.BeginNativeDataTransfer()
	if err != nil {
		return status, err
	}
	defer lease.Close()
	directories, locks, err := lockReplicaExerciseStores(ctx, input)
	if err != nil {
		return unavailable()
	}
	defer func() {
		for _, lock := range locks {
			lock.Close()
		}
	}()
	workspaces := make([]string, len(input.VMs))
	for i, vm := range input.VMs {
		workspaces[i] = filepath.Join(directories[vm.StoreID], fmt.Sprintf("run-%s-%d", id, i))
	}
	sockets := make(map[string]string)
	portLimit := make(map[string]int)
	for _, vm := range input.VMs {
		portLimit[vm.Segment]++
	}
	for _, vm := range input.VMs {
		if sockets[vm.Segment] != "" {
			continue
		}
		path := filepath.Join(runtime, fmt.Sprintf("net%d", len(sockets)))
		segment, err := newRecoveryExerciseSegment(path, portLimit[vm.Segment])
		if err != nil {
			return unavailable()
		}
		defer segment.Close()
		sockets[vm.Segment] = path
	}

	guests := make([]replicaExerciseVM, len(input.VMs))
	status.Steps = make([]backup.ReplicaNetworkExerciseStep, len(input.VMs))
	// This also runs if the enclosing service is canceled. The template's
	// cgroup and runtime directory cover abrupt process death.
	defer func() {
		for _, vm := range guests {
			if vm.guest != nil {
				vm.guest.stop()
			}
		}
	}()
	positions := make(map[string]int, len(input.VMs))
	for i, vm := range input.VMs {
		if ctx.Err() != nil {
			break
		}
		step := backup.ReplicaNetworkExerciseStep{VMID: vm.VMID, PointID: vm.PointID}
		positions[vm.VMID] = i
		if !replicaExerciseDependencies(ctx, vm.DependsOn, positions, guests, status.Steps) {
			step.State, step.ErrorCode = "skipped", "vm_recovery_dependency_failed"
			status.Steps[i] = step
			continue
		}
		node := filepath.Join(runtime, fmt.Sprintf("guest%d", i))
		status.Steps[i], guests[i] = startReplicaNetworkStep(ctx, vm, workspaces[i], node, sockets[vm.Segment])
	}
	return finishReplicaNetworkExercise(ctx, status, guests), ctx.Err()
}

func lockReplicaExerciseStores(ctx context.Context, input backup.ReplicaNetworkExerciseRequest) (map[string]string, []*os.File, error) {
	directories := make(map[string]string)
	for _, vm := range input.VMs {
		if directories[vm.StoreID] != "" {
			continue
		}
		mount, err := backup.VMStoreWriteMount(ctx, vm.StoreID)
		if err != nil {
			return nil, nil, err
		}
		directories[vm.StoreID] = filepath.Join(mount, ".bbhyper-replica-exercises")
	}
	paths := make([]string, 0, len(directories))
	for _, directory := range directories {
		paths = append(paths, directory)
	}
	slices.Sort(paths)
	var locks []*os.File
	for _, directory := range slices.Compact(paths) {
		lock, err := lockRestoreCheckDirectory(directory)
		if err == nil {
			locks = append(locks, lock)
			err = clearReplicaExerciseWorkspaces(directory)
		}
		if err != nil {
			for _, held := range locks {
				held.Close()
			}
			return nil, nil, err
		}
	}
	return directories, locks, nil
}

// All jobs use the same exclusive directory lock. Once held, a run directory
// from either exercise mode can only belong to a stopped worker.
func clearReplicaExerciseWorkspaces(directory string) error {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name, found := strings.CutPrefix(entry.Name(), "run-")
		if !found || !entry.IsDir() || len(name) < 38 || name[36] != '-' || !backup.ValidID(name[:36]) {
			continue
		}
		slot, err := strconv.ParseUint(name[37:], 10, 7)
		if err != nil || strconv.FormatUint(slot, 10) != name[37:] {
			continue
		}
		if err := os.RemoveAll(filepath.Join(directory, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func startReplicaNetworkStep(ctx context.Context, vm backup.ReplicaNetworkExerciseVM, work, runtime, segment string) (backup.ReplicaNetworkExerciseStep, replicaExerciseVM) {
	address, _ := netip.ParsePrefix(vm.IPv4)
	options := RestoreCheckOptions{
		Timeout: time.Duration(vm.TimeoutSeconds) * time.Second, Application: vm.Application, Arguments: vm.Arguments,
		exercise: &restoredExerciseNetwork{directory: segment, mac: network.MAC(vm.VMID), address: address, configure: vm.ConfigureIPv4},
	}
	result, guest, verified := launchReplicaExerciseVM(ctx, NewID(), vm, work, runtime, options)
	return backup.ReplicaNetworkExerciseStep{
		VMID: vm.VMID, PointID: vm.PointID, State: result.State, ErrorCode: result.ErrorCode, AddressVerified: verified, Result: result,
	}, guest
}

func replicaExerciseDependencies(ctx context.Context, dependencies []string, positions map[string]int, guests []replicaExerciseVM, steps []backup.ReplicaNetworkExerciseStep) bool {
	for _, id := range dependencies {
		position := positions[id]
		if steps[position].State != "completed" || guests[position].guest == nil || !guests[position].guest.running(ctx) {
			// A dependency that stopped after its initial check is a failed
			// dependency for every later VM that still requires it.
			if steps[position].State == "completed" {
				failReplicaExerciseGuest(&steps[position])
			}
			return false
		}
	}
	return true
}

func launchReplicaExerciseVM(ctx context.Context, id string, input backup.ReplicaNetworkExerciseVM, work, runtime string,
	options RestoreCheckOptions,
) (*backup.ReplicaRestoreCheckStatus, replicaExerciseVM, bool) {
	var guest replicaExerciseVM
	failed := func(code string) (*backup.ReplicaRestoreCheckStatus, replicaExerciseVM, bool) {
		return &backup.ReplicaRestoreCheckStatus{RestoreCheckStatus: backup.RestoreCheckStatus{State: "failed", ErrorCode: code}}, guest, false
	}
	repository, _, err := backup.OpenLocalDiskReplica(ctx, input.StoreID, input.VMID, input.ReplicaID, false)
	if errors.Is(err, backup.ErrLocalBackupStorage) {
		return failed("backup_repository_unavailable")
	}
	if err != nil {
		return failed(restoreCheckFailure(err, ""))
	}
	defer repository.Close()
	point, err := repository.OpenPoint(input.PointID)
	if err != nil {
		return failed(restoreCheckFailure(err, ""))
	}
	defer point.Close()
	if point.SHA256 != input.ManifestSHA256 || point.Manifest.VMID != input.VMID || point.Manifest.ChunkedDisk == nil {
		return failed("backup_catalog_integrity")
	}
	report := backup.RestoreReport{ID: id, TestVMID: NewID(), RecoveryPointID: point.Manifest.ID, ManifestSHA256: point.SHA256,
		StartedAt: time.Now().UTC(), BackupCompleted: true, ApplicationHealthStatus: "not-run"}
	var addressVerified bool
	if err := os.Mkdir(work, 0700); err != nil {
		return failed(restoreCheckFailure(err, ""))
	}
	guest.work = work
	err = os.Mkdir(runtime, 0700)
	if err == nil {
		err = startAndCheckExerciseVM(ctx, &guest, point, work, runtime, options, &report, &addressVerified)
	}
	if err != nil && report.ErrorCode == "" {
		report.ErrorCode = restoreCheckFailure(err, report.ApplicationHealthStatus)
	}
	if err != nil && guest.guest != nil {
		guest.guest.stop()
		guest.guest = nil
	}
	report.FinishedAt = time.Now().UTC()
	return &backup.ReplicaRestoreCheckStatus{
		RestoreCheckStatus: backupCheckStatus(report),
		CapturedAt:         point.Manifest.CreatedAt,
		ActualRPOSeconds:   backup.RecoverySeconds(point.Manifest.CreatedAt, report.StartedAt),
		ActualRTOSeconds:   backup.RecoverySeconds(report.StartedAt, report.ReadyAt),
	}, guest, addressVerified
}

func startAndCheckExerciseVM(ctx context.Context, guest *replicaExerciseVM, point *backup.Point, work, runtime string,
	options RestoreCheckOptions, report *backup.RestoreReport, addressVerified *bool,
) error {
	vm, err := backupRestoreDefinition(point, BackupRestoreOptions{VMID: report.TestVMID, Name: "BBHyper replica exercise"}, "")
	if err != nil {
		return err
	}
	if _, err := restoreBackupFiles(ctx, point, vm, work, true, nil); err != nil {
		return err
	}
	report.IntegrityVerified = true
	guest.guest, err = launchRestoredTestGuest(ctx, vm, work, runtime, options)
	if err != nil {
		return err
	}
	check, cancel := context.WithTimeout(ctx, options.Timeout)
	defer cancel()
	return guest.guest.check(check, options, report, addressVerified)
}

func failReplicaExerciseGuest(step *backup.ReplicaNetworkExerciseStep) {
	step.State, step.ErrorCode = "failed", "backup_check_failed"
	step.Result.Report.ErrorCode = step.ErrorCode
	step.Result.State, step.Result.ErrorCode = step.State, step.ErrorCode
}

func finishReplicaNetworkExercise(ctx context.Context, status backup.ReplicaNetworkExerciseStatus, guests []replicaExerciseVM) backup.ReplicaNetworkExerciseStatus {
	var oldest, lastReady time.Time
	allPassed, allCaptured := true, true
	// Check readiness while all passed guests are still alive. A stopped
	// guest must not contribute a successful group recovery time.
	for i, vm := range guests {
		if status.Steps[i].State == "completed" && (vm.guest == nil || !vm.guest.running(ctx)) {
			failReplicaExerciseGuest(&status.Steps[i])
		}
	}
	for i, vm := range guests {
		step := &status.Steps[i]
		if vm.guest != nil {
			vm.guest.stop()
			guests[i].guest = nil
		}
		cleanup := vm.work == "" || os.RemoveAll(vm.work) == nil
		status.CleanupCompleted = status.CleanupCompleted && cleanup
		if step.Result == nil || step.Result.CapturedAt.IsZero() || step.Result.CapturedAt.After(status.StartedAt) {
			allCaptured = false
		} else if oldest.IsZero() || step.Result.CapturedAt.Before(oldest) {
			oldest = step.Result.CapturedAt
		}
		if result := step.Result; result != nil && result.Report != nil {
			report := result.Report
			report.CleanupCompleted = cleanup
			if !cleanup {
				step.State, step.ErrorCode = "failed", "backup_check_cleanup_failed"
				report.ErrorCode = step.ErrorCode
				result.State, result.ErrorCode = step.State, step.ErrorCode
			}
			if report.ReadyAt.After(lastReady) {
				lastReady = report.ReadyAt
			}
		}
		allPassed = allPassed && step.State == "completed"
	}
	status.FinishedAt = time.Now().UTC()
	if allCaptured {
		status.ActualRPOSeconds = backup.RecoverySeconds(oldest, status.StartedAt)
	}
	switch {
	case !status.CleanupCompleted:
		status.ErrorCode = "backup_check_cleanup_failed"
	case allPassed:
		status.State = "completed"
		status.ActualRTOSeconds = backup.RecoverySeconds(status.StartedAt, lastReady)
	default:
		status.ErrorCode = "backup_check_failed"
	}
	return status
}
