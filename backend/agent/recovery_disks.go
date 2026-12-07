package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os/exec"
	"time"

	"virtualization-platform/compute-engine"
)

func (l Linux) ReadRecoveryDisks(ctx context.Context, _ string, _ struct{}) (compute.RecoveryDiskInventory, error) {
	result, err := compute.ReadRecoveryDisks(ctx)
	if err != nil {
		slog.Warn("Cannot read recovery disks", "error", err)
		return compute.RecoveryDiskInventory{}, VMError{"recovery_disks_unavailable"}
	}
	return result, nil
}

const recoveryDiskAnalysisDeadline = 23 * time.Second

func (l Linux) InspectRecoveryDisk(ctx context.Context, _ string, source compute.RecoveryDiskAnalysisRequest) (compute.RecoveryDiskAnalysis, error) {
	// Run separately from the agent's protected procfs so Bubblewrap can
	// provide a private procfs and network namespace to the image tools.
	args := []string{"--quiet", "--wait", "--pipe", "--collect", "--unit=bbhyper-recovery-inspect",
		"-p", "Type=oneshot", "-p", "TimeoutStartSec=19s", "-p", "ProtectSystem=strict", "-p", "ProtectHome=yes",
		"-p", "PrivateTmp=yes", "-p", "NoNewPrivileges=yes", "-p", "RestrictAddressFamilies=AF_UNIX AF_NETLINK",
		"--", "/usr/lib/bbhyper/bbhyper-compute", "recovery-inspect",
		"--source-vm", source.VMID, "--revision", source.Revision}
	if source.DiskID != "" {
		args = append(args, "--disk", source.DiskID)
	}
	output, err := exec.CommandContext(ctx, "/usr/bin/systemd-run", args...).Output()
	var failure *exec.ExitError
	if errors.As(err, &failure) && failure.ExitCode() == compute.RecoveryAnalysisChangedExitCode {
		return compute.RecoveryDiskAnalysis{}, VMError{"recovery_disk_analysis_changed"}
	}
	if err != nil {
		slog.Warn("Cannot inspect recovery disk", "error", err)
		return compute.RecoveryDiskAnalysis{}, VMError{"recovery_disk_analysis_unavailable"}
	}
	var report compute.RecoveryDiskAnalysis
	if json.Unmarshal(output, &report) == nil && report.ValidFor(source) {
		return report, nil
	}
	return compute.RecoveryDiskAnalysis{}, VMError{"recovery_disk_analysis_unavailable"}
}

func recoveryDiskAnalysisHandler(agentID string,
	inspect func(context.Context, string, compute.RecoveryDiskAnalysisRequest) (compute.RecoveryDiskAnalysis, error)) http.HandlerFunc {
	handler := timedOperationHandler(agentID, make(chan struct{}, 1), "invalid_recovery_disk_analysis", inspect,
		func(id string, input compute.RecoveryDiskAnalysisRequest) bool { return id == agentID && input.Valid() },
		recoveryDiskAnalysisDeadline)
	return func(w http.ResponseWriter, r *http.Request) {
		if !verifiedControllerTLS(r) {
			writeVM(w, http.StatusForbidden, VMError{"recovery_disk_analysis_unavailable"})
			return
		}
		handler(w, r)
	}
}

func (c *Client) InspectRecoveryDisk(ctx context.Context, agentID string, source compute.RecoveryDiskAnalysisRequest) (compute.RecoveryDiskAnalysis, error) {
	var report compute.RecoveryDiskAnalysis
	if !ValidID(agentID) || !source.Valid() {
		return report, ErrProtocol
	}
	ctx, cancel := context.WithTimeout(ctx, recoveryDiskAnalysisDeadline+2*time.Second)
	defer cancel()
	err := c.jsonOperation(ctx, agentID, "/v1/storage/"+agentID+"/recovery-disk-analysis", source, &report)
	if err == nil && !report.ValidFor(source) {
		return compute.RecoveryDiskAnalysis{}, ErrProtocol
	}
	return report, err
}

func (c *Client) ReadRecoveryDisks(ctx context.Context, agentID string) (compute.RecoveryDiskInventory, error) {
	if !ValidID(agentID) {
		return compute.RecoveryDiskInventory{}, VMError{"invalid_recovery_disks"}
	}
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	var result compute.RecoveryDiskInventory
	if err := c.jsonOperationLimit(ctx, agentID, "/v1/storage/"+agentID+"/recovery-disks",
		struct{}{}, &result, 8*1024*1024); err != nil {
		return compute.RecoveryDiskInventory{}, err
	}
	if !result.Valid() {
		return compute.RecoveryDiskInventory{}, ErrProtocol
	}
	return result, nil
}
