//go:build linux

package compute

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"time"

	"virtualization-platform/cluster-engine"
)

func RunHAGuestChecks(ctx context.Context, logger *slog.Logger) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	var after int64
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if _, err := os.Stat(ownershipDirectory); errors.Is(err, os.ErrNotExist) {
				after = 0
				continue
			}
			node, err := localOwnershipNode()
			if err == nil {
				poll, stop := context.WithTimeout(ctx, 10*time.Second)
				after, err = cluster.ReconcileLocalHAGuestChecks(poll, node, after, probeHAGuest)
				stop()
			}
			if err != nil && ctx.Err() == nil {
				logger.Debug("could not reconcile HA guest checks", "error", err.Error())
			}
		}
	}
}

func probeHAGuest(ctx context.Context, claim cluster.Claim, target cluster.HAGuestCheckTarget) (string, error) {
	definition, err := Load(DefinitionsDir, claim.VM.ID)
	if errors.Is(err, os.ErrNotExist) {
		return cluster.HAGuestInterrupted, nil
	}
	if err != nil {
		return "", err
	}
	if definition.Ownership != claim || !definition.GuestAgentEnabled {
		return cluster.HAGuestInterrupted, nil
	}
	invocation, err := vmServiceInvocation(ctx, definition.ID)
	if err != nil {
		return "", err
	}
	if invocation != target.InvocationID {
		return cluster.HAGuestInterrupted, nil
	}
	report, err := readGuestAgent(ctx, definition, SocketPath(definition.ID), false)
	if err != nil || report.State != GuestAgentResponsive {
		return "", err
	}
	invocation, err = vmServiceInvocation(ctx, definition.ID)
	if err != nil {
		return "", err
	}
	if invocation != target.InvocationID {
		return cluster.HAGuestInterrupted, nil
	}
	return cluster.HAGuestResponsive, nil
}

func vmServiceInvocation(ctx context.Context, vm string) (string, error) {
	probe, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	output, err := exec.CommandContext(probe, "/usr/bin/systemctl", "show", "--property=InvocationID",
		"--value", "bbhyper-vm@"+vm+".service").Output()
	return strings.TrimSpace(string(output)), err
}
