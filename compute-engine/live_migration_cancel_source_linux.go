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
	err := withAuthorizedLiveMigrationSource(ctx, input, cluster.ConfirmHostLiveMigrationSourceCancellation, func(socket, unit string) error {
		if err := cancelLiveMigrationSource(ctx, input, DefinitionsDir, socket, unit); err != nil {
			return err
		}
		return clearLiveMigrationTransport(input.Handoff, false)
	})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrLiveMigrationSourceCancellation, err)
	}
	return nil
}

// CancelPreparedLiveMigrationSource uses the root-owned preparation even if
// the controller lost the response before recording the source invocation.
func CancelPreparedLiveMigrationSource(ctx context.Context, input LiveMigrationPreparation) error {
	err := withAuthorizedLiveMigrationDefinition(ctx, input, cluster.ConfirmHostLiveMigrationSourceCancellation,
		func(_ Definition, socket, unit string) error {
			if err := cancelPreparedLiveMigrationSource(ctx, input, DefinitionsDir, socket, unit); err != nil {
				return err
			}
			return clearLiveMigrationTransport(input.Handoff, false)
		})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrLiveMigrationSourceCancellation, err)
	}
	return nil
}

func cancelPreparedLiveMigrationSource(ctx context.Context, input LiveMigrationPreparation, journal, socket, unitName string) error {
	if !input.Valid() || !trustedLiveMigrationJournal(journal) {
		return ErrLiveMigrationSourceCancellation
	}
	var prepared liveMigrationSourceRecord
	if err := readPrivateJobRecord(journal, liveMigrationSourcePreparationName(input.Handoff), &prepared); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// TLS and migration startup require this record. The definition
			// lock and cancelling quorum state prevent a later preparation.
			return SyncDefinitions(journal)
		}
		return err
	}
	if prepared.Request.Handoff != input.Handoff || prepared.Request.DefinitionRevision != input.DefinitionRevision ||
		prepared.PID <= 1 || !validLiveMigrationUnitGroup(prepared.Group, unitName) {
		return ErrLiveMigrationSourceCancellation
	}
	return cancelLiveMigrationSourceInvocation(ctx, prepared.Request, journal, socket, unitName, prepared.PID)
}

func cancelLiveMigrationSource(ctx context.Context, input LiveMigrationVMRequest, journal, socket, unitName string) error {
	return cancelLiveMigrationSourceInvocation(ctx, input, journal, socket, unitName, 0)
}

func cancelLiveMigrationSourceInvocation(ctx context.Context, input LiveMigrationVMRequest, journal, socket, unitName string, expectedPID int32) error {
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
		pid, err := liveMigrationMonitorPID(monitor, unit.group)
		if err != nil {
			return err
		}
		if expectedPID != 0 && pid != expectedPID {
			return ErrLiveMigrationSourceCancellation
		}
		if err := confirmQEMUOutgoingCancellation(probe, monitor, input.Handoff.ID); err != nil {
			return err
		}
		return cancelLiveMigrationSourceMirror(probe, monitor, journal, input)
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
