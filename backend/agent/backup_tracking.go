package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"time"

	"virtualization-platform/compute-engine"
)

func (l Linux) VMBackupTracking(ctx context.Context, vm string, _ struct{}) (compute.BackupTrackingReport, error) {
	retired, err := compute.DefinitionRetired(compute.DefinitionsDir, vm)
	if err != nil {
		return compute.BackupTrackingReport{}, err
	}
	if retired {
		return compute.BackupTrackingReport{}, VMError{"vm_not_found"}
	}
	_, err = compute.Load(compute.DefinitionsDir, vm)
	if errors.Is(err, os.ErrNotExist) {
		return compute.BackupTrackingReport{}, VMError{"vm_not_found"}
	}
	if err != nil {
		return compute.BackupTrackingReport{}, err
	}
	// Like disk import preview, the read-only service needs its own mount
	// namespace so Bubblewrap can mount an isolated procfs for qemu-img.
	data, diagnostics, err := runLocalSystemService(ctx, defaultNodeUpdateTransactions, nil, 5*time.Second, &systemServiceSandbox{},
		"/usr/lib/bbhyper/bbhyper-compute", "backup-tracking", vm)
	if err != nil {
		slog.Warn("could not read VM backup tracking", "vm", vm, "error", err, "worker", diagnostics)
		return compute.BackupTrackingReport{}, err
	}
	var report compute.BackupTrackingReport
	if json.Unmarshal(data, &report) != nil || !report.Valid(vm) {
		return compute.BackupTrackingReport{}, ErrProtocol
	}
	return report, nil
}

func (l Linux) ResetVMBackupTracking(ctx context.Context, vm string, request compute.BackupTrackingReset) (compute.BackupTrackingReport, error) {
	if !ValidID(vm) || !request.Valid() {
		return compute.BackupTrackingReport{}, VMError{"invalid_vm_backup_tracking_reset"}
	}
	// The operation can write the selected VM's QCOW2 file. Other VM
	// directories remain protected even when the VM is offline.
	sandbox := &systemServiceSandbox{writablePaths: []string{
		"-/var/lib/private/bbhyper-guest-" + vm,
		"-/var/lib/bbhyper-guest-" + vm,
	}}
	data, diagnostics, err := runLocalSystemService(ctx, defaultNodeUpdateTransactions, nil, 12*time.Second, sandbox,
		"/usr/lib/bbhyper/bbhyper-compute", "backup-tracking-reset", vm, request.Revision, "--confirm")
	if err != nil {
		slog.Warn("could not reset VM backup tracking", "vm", vm, "error", err, "worker", diagnostics)
		return compute.BackupTrackingReport{}, err
	}
	var result compute.BackupTrackingResetResult
	if json.Unmarshal(data, &result) != nil || !result.Valid(vm) {
		return compute.BackupTrackingReport{}, ErrProtocol
	}
	if result.ErrorCode != "" {
		return compute.BackupTrackingReport{}, VMError{result.ErrorCode}
	}
	return *result.Report, nil
}

func (c *Client) ResetVMBackupTracking(ctx context.Context, agentID, vm string, request compute.BackupTrackingReset) (compute.BackupTrackingReport, error) {
	if !ValidID(agentID) || !ValidID(vm) || !request.Valid() {
		return compute.BackupTrackingReport{}, ErrProtocol
	}
	var report compute.BackupTrackingReport
	err := c.jsonOperation(ctx, agentID, "/v1/vms/"+vm+"/backup-tracking/reset", request, &report)
	if err == nil && (!report.Valid(vm) || report.State != compute.BackupTrackingUnconfigured) {
		return compute.BackupTrackingReport{}, ErrProtocol
	}
	return report, err
}

func (c *Client) VMBackupTracking(ctx context.Context, agentID, vm string) (compute.BackupTrackingReport, error) {
	if !ValidID(agentID) || !ValidID(vm) {
		return compute.BackupTrackingReport{}, VMError{"vm_not_found"}
	}
	var result compute.BackupTrackingReport
	err := c.jsonOperation(ctx, agentID, "/v1/vms/"+vm+"/backup-tracking", struct{}{}, &result)
	if err == nil && !result.Valid(vm) {
		return compute.BackupTrackingReport{}, ErrProtocol
	}
	return result, err
}
