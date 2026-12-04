package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"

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
	command := exec.CommandContext(ctx, "/usr/bin/systemd-run", "--quiet", "--wait", "--pipe", "--collect",
		"-p", "Type=oneshot", "-p", "TimeoutStartSec=5s", "-p", "ProtectSystem=strict", "-p", "ProtectHome=yes",
		"-p", "NoNewPrivileges=yes", "-p", "PrivateNetwork=yes", "-p", "RestrictAddressFamilies=AF_UNIX AF_NETLINK",
		"--", "/usr/lib/bbhyper/bbhyper-compute", "backup-tracking", vm)
	data, err := command.Output()
	if err != nil {
		var failure *exec.ExitError
		if errors.As(err, &failure) {
			slog.Warn("could not read VM backup tracking", "vm", vm, "error", err, "worker", string(failure.Stderr))
		}
		return compute.BackupTrackingReport{}, err
	}
	var report compute.BackupTrackingReport
	if json.Unmarshal(data, &report) != nil || !report.Valid(vm) {
		return compute.BackupTrackingReport{}, ErrProtocol
	}
	return report, nil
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
