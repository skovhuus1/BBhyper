//go:build linux

package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"virtualization-platform/cluster-engine"
)

var ErrLiveMigrationSourceCancellation = errors.New("the source did not confirm cancellation of the live migration")

// CancelLiveMigrationSource confirms the outgoing transfer has stopped on the
// original source, while the source retains its claim and quorum bars cutover.
func CancelLiveMigrationSource(ctx context.Context, input LiveMigrationVMRequest) error {
	if os.Geteuid() != 0 || !input.Valid() {
		return ErrLiveMigrationSourceCancellation
	}
	node, err := localOwnershipNode()
	if err != nil {
		return err
	}
	vm := input.Handoff.Previous.VM.ID
	err = WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		d, err := Load(DefinitionsDir, vm)
		if err != nil {
			return err
		}
		if d.Revision() != input.DefinitionRevision || d.Ownership != input.Handoff.Previous {
			return ErrLiveMigrationSourceCancellation
		}
		if err := EnsureVMStorageMoveIdle(DefinitionsDir, vm); err != nil {
			return err
		}
		if err := cluster.ConfirmHostLiveMigrationSourceCancellation(ctx, ownershipDirectory, node, input.Handoff); err != nil {
			return err
		}
		return cancelLiveMigrationSource(ctx, input, DefinitionsDir, SocketPath(vm), "bbhyper-vm@"+vm+".service")
	})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrLiveMigrationSourceCancellation, err)
	}
	return nil
}

func cancelLiveMigrationSource(ctx context.Context, input LiveMigrationVMRequest, journal, socket, unitName string) error {
	if !input.Valid() || !trustedLiveMigrationJournal(journal) {
		return ErrLiveMigrationSourceCancellation
	}
	name := ".live-source-cancel-" + input.Handoff.Previous.VM.ID + "-" + input.Handoff.ID + ".json"
	var saved LiveMigrationVMRequest
	if err := readPrivateJobRecord(journal, name, &saved); err == nil {
		if saved != input {
			return ErrLiveMigrationSourceCancellation
		}
		return SyncDefinitions(journal)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	unit, err := readLiveMigrationUnit(ctx, unitName)
	if err != nil {
		return err
	}
	if unit.state != "active" || unit.invocation != input.Invocation || unit.pid <= 1 ||
		!validLiveMigrationUnitGroup(unit.group, unitName) {
		return ErrLiveMigrationSourceCancellation
	}
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	err = withMonitor(probe, socket, func(monitor *qmp) error {
		if _, err := liveMigrationMonitorPID(monitor, unit.group); err != nil {
			return err
		}
		return confirmQEMUOutgoingCancellation(probe, monitor, input.Handoff.ID)
	})
	if err != nil {
		return err
	}
	return writePrivateJobRecord(journal, name, input)
}

func confirmQEMUOutgoingCancellation(ctx context.Context, monitor *qmp, operation string) error {
	issued := false
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		var migration struct {
			Status string `json:"status"`
		}
		if err := monitor.call("query-migrate", &migration); err != nil {
			return err
		}
		switch migration.Status {
		case "", "none", "cancelled", "failed":
			// A terminal result can belong to a prior attempt. In that case
			// there is no outgoing transfer to cancel or TLS state to change.
			var machine Status
			if err := monitor.call("query-status", &machine); err != nil {
				return err
			}
			if (machine.State == "running" && machine.Running) || (machine.State == "paused" && !machine.Running) {
				return nil
			}
		case "setup", "active", "pre-switchover", "cancelling":
			identity, err := qemuMigrationTLSIdentity(monitor)
			if err != nil {
				return err
			}
			if identity != liveMigrationTLSPrefix+operation {
				return ErrLiveMigrationSourceCancellation
			}
			if !issued && migration.Status != "cancelling" {
				if err := monitor.call("migrate_cancel", nil); err != nil {
					return err
				}
				issued = true
			}
		default:
			return ErrLiveMigrationSourceCancellation
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
