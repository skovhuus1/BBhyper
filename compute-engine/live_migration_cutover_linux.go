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

var ErrLiveMigrationSourceCutover = errors.New("the live migration source did not confirm cutover")

// CheckLiveMigrationSourceReady observes the source at QEMU's switchover
// barrier while the cluster reservation is still cancellable.
func CheckLiveMigrationSourceReady(ctx context.Context, input LiveMigrationVMRequest) error {
	err := withAuthorizedLiveMigrationSource(ctx, input, cluster.ConfirmHostLiveMigrationSourceReadiness, func(socket, unit string) error {
		return checkLiveMigrationSourceReady(ctx, input, DefinitionsDir, socket, unit)
	})
	if err != nil {
		return fmt.Errorf("%w: %w", cluster.ErrLiveMigrationNotReady, err)
	}
	return nil
}

// ContinueLiveMigrationSource sends the final guest state only for the sealed
// operation. Fencing and transferring ownership remain separate decisions.
func ContinueLiveMigrationSource(ctx context.Context, input LiveMigrationVMRequest) error {
	err := withAuthorizedLiveMigrationSource(ctx, input, cluster.ConfirmHostLiveMigrationCutover, func(socket, unit string) error {
		return continueLiveMigrationSource(ctx, input, DefinitionsDir, socket, unit)
	})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrLiveMigrationSourceCutover, err)
	}
	return nil
}

func checkLiveMigrationSourceReady(ctx context.Context, input LiveMigrationVMRequest, journal, socket, unit string) error {
	return withLiveMigrationCutoverMonitor(ctx, input, socket, unit, func(_ context.Context, monitor *qmp) error {
		if err := verifyQEMUMigrationBarrier(monitor); err != nil {
			return err
		}
		return verifyLiveMigrationSourceMirrorReady(monitor, journal, input, nil)
	})
}

func verifyQEMUMigrationBarrier(monitor *qmp) error {
	var migration struct {
		Status string `json:"status"`
	}
	if err := monitor.call("query-migrate", &migration); err != nil {
		return err
	}
	if migration.Status == "failed" || migration.Status == "cancelled" {
		return ErrLiveMigrationTransferFailed
	}
	if migration.Status != "pre-switchover" {
		return cluster.ErrLiveMigrationNotReady
	}
	var machine Status
	if err := monitor.call("query-status", &machine); err != nil {
		return err
	}
	if machine.Running {
		return cluster.ErrLiveMigrationNotReady
	}
	return nil
}

func continueLiveMigrationSource(ctx context.Context, input LiveMigrationVMRequest, journal, socket, unit string) error {
	if !input.Valid() || !trustedLiveMigrationJournal(journal) {
		return ErrLiveMigrationSourceCutover
	}
	name := ".live-source-cutover-" + input.Handoff.Previous.VM.ID + "-" + input.Handoff.ID + ".json"
	var saved LiveMigrationVMRequest
	if err := readPrivateJobRecord(journal, name, &saved); err == nil {
		if saved != input {
			return ErrLiveMigrationSourceCutover
		}
		return SyncDefinitions(journal)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := withLiveMigrationCutoverMonitor(ctx, input, socket, unit,
		func(probe context.Context, monitor *qmp) error {
			if err := sealLiveMigrationSourceDisk(probe, monitor, journal, input); err != nil {
				return err
			}
			return advanceQEMUOutgoingCutover(probe, monitor)
		}); err != nil {
		return err
	}
	return writePrivateJobRecord(journal, name, input)
}

func withLiveMigrationCutoverMonitor(ctx context.Context, input LiveMigrationVMRequest, socket, unitName string,
	action func(context.Context, *qmp) error,
) error {
	if !input.Valid() {
		return ErrLiveMigrationSourceCutover
	}
	unit, err := readLiveMigrationUnit(ctx, unitName)
	if err != nil {
		return err
	}
	if unit.state != "active" || unit.invocation != input.Invocation || unit.pid <= 1 ||
		!validLiveMigrationUnitGroup(unit.group, unitName) {
		return ErrLiveMigrationSourceCutover
	}
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return withMonitor(probe, socket, func(monitor *qmp) error {
		if _, err := liveMigrationMonitorPID(monitor, unit.group); err != nil {
			return err
		}
		identity, err := qemuMigrationTLSIdentity(monitor)
		if err != nil {
			return err
		}
		if identity != liveMigrationTLSPrefix+input.Handoff.ID {
			return ErrLiveMigrationSourceCutover
		}
		return action(probe, monitor)
	})
}

func advanceQEMUOutgoingCutover(ctx context.Context, monitor *qmp) error {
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
		case "pre-switchover":
			if !issued {
				var machine Status
				if err := monitor.call("query-status", &machine); err != nil {
					return err
				}
				if machine.Running {
					return ErrLiveMigrationSourceCutover
				}
				if err := monitor.callWith("migrate-continue", map[string]string{"state": "pre-switchover"}, nil); err != nil {
					return err
				}
				issued = true
			}
		case "device", "active":
			// A prior invocation may have sent migrate-continue. Observe
			// progress without asking QEMU to start another transfer.
		case "completed":
			var machine Status
			if err := monitor.call("query-status", &machine); err != nil {
				return err
			}
			if !machine.Running && machine.State == "postmigrate" {
				return nil
			}
		default:
			return ErrLiveMigrationSourceCutover
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
