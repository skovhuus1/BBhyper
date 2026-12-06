//go:build linux

package compute

import (
	"context"
	"errors"
	"os"
	"time"

	"virtualization-platform/cluster-engine"
)

// PrepareLiveMigrationSource returns the stored configuration and records the
// source QEMU that owns it for this reserved handoff.
func PrepareLiveMigrationSource(ctx context.Context, input LiveMigrationPreparation) (LiveMigrationSource, error) {
	var source LiveMigrationSource
	err := withAuthorizedLiveMigrationDefinition(ctx, input, cluster.ConfirmHostLiveMigrationSourceReadiness,
		func(d Definition, socket, unit string) error {
			if err := validateFailoverConfiguration(d); err != nil {
				return err
			}
			request, err := captureLiveMigrationSource(ctx, input, DefinitionsDir, socket, unit)
			if err != nil {
				return err
			}
			source = LiveMigrationSource{Request: request, Definition: d}
			return nil
		})
	return source, err
}

// InspectLiveMigrationSource reads the current definition and checks the
// running QEMU process while the source still owns the VM.
func InspectLiveMigrationSource(ctx context.Context, input LiveMigrationPreparation) (LiveMigrationSource, error) {
	var source LiveMigrationSource
	err := withAuthorizedLiveMigrationDefinition(ctx, input,
		func(ctx context.Context, directory string, node cluster.NodeBoot, move cluster.Handoff) error {
			return cluster.ConfirmHostLiveMigrationInspection(ctx, directory, node, move, false)
		}, func(d Definition, socket, unitName string) error {
			if err := validateFailoverConfiguration(d); err != nil {
				return err
			}
			unit, request, err := readLiveMigrationSourceRuntime(ctx, input, unitName, nil)
			if err != nil {
				return err
			}
			if _, err := inspectLiveMigrationSourceQMP(ctx, socket, unit, 0); err != nil {
				return err
			}
			source = LiveMigrationSource{Request: request, Definition: d}
			return nil
		})
	return source, err
}

func liveMigrationSourcePreparationName(move cluster.Handoff) string {
	return ".live-source-preparation-" + move.Previous.VM.ID + "-" + move.ID + ".json"
}

func captureLiveMigrationSource(ctx context.Context, input LiveMigrationPreparation, journal, socket, unitName string) (LiveMigrationVMRequest, error) {
	var empty LiveMigrationVMRequest
	if !input.Valid() || !trustedLiveMigrationJournal(journal) {
		return empty, cluster.ErrOwnershipConflict
	}
	name := liveMigrationSourcePreparationName(input.Handoff)
	var saved liveMigrationSourceRecord
	err := readPrivateJobRecord(journal, name, &saved)
	retrying := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return empty, err
	}
	var prior *liveMigrationSourceRecord
	if retrying {
		prior = &saved
	}
	unit, request, err := readLiveMigrationSourceRuntime(ctx, input, unitName, prior)
	if err != nil {
		return empty, err
	}
	peer, err := inspectLiveMigrationSourceQMP(ctx, socket, unit, saved.PID)
	if err != nil {
		return empty, err
	}
	if retrying {
		if err := SyncDefinitions(journal); err != nil {
			return empty, err
		}
	} else if err := writePrivateJobRecord(journal, name, liveMigrationSourceRecord{Request: request, Group: unit.group, PID: peer}); err != nil {
		return empty, err
	}
	return request, nil
}

func readLiveMigrationSourceRuntime(ctx context.Context, input LiveMigrationPreparation, unitName string, prior *liveMigrationSourceRecord) (liveMigrationUnit, LiveMigrationVMRequest, error) {
	unit, err := readLiveMigrationUnit(ctx, unitName)
	if err != nil {
		return liveMigrationUnit{}, LiveMigrationVMRequest{}, err
	}
	request := LiveMigrationVMRequest{Handoff: input.Handoff, DefinitionRevision: input.DefinitionRevision, Invocation: unit.invocation}
	if prior != nil && (prior.Request != request || prior.Group != unit.group || prior.PID <= 1) {
		return liveMigrationUnit{}, LiveMigrationVMRequest{}, cluster.ErrOwnershipConflict
	}
	if !request.Valid() || unit.state != "active" || unit.pid <= 1 || !validLiveMigrationUnitGroup(unit.group, unitName) {
		return liveMigrationUnit{}, LiveMigrationVMRequest{}, cluster.ErrLiveMigrationNotReady
	}
	return unit, request, nil
}

func inspectLiveMigrationSourceQMP(ctx context.Context, socket string, unit liveMigrationUnit, previousPID int32) (int32, error) {
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var peer int32
	err := withMonitor(probe, socket, func(monitor *qmp) error {
		pid, err := liveMigrationMonitorPID(monitor, unit.group)
		if err != nil {
			return err
		}
		peer = pid
		if previousPID != 0 {
			if previousPID != peer {
				return cluster.ErrOwnershipConflict
			}
			return nil
		}
		var runtime Status
		if err := monitor.call("query-status", &runtime); err != nil {
			return err
		}
		var migration struct {
			Status string `json:"status"`
		}
		if err := monitor.call("query-migrate", &migration); err != nil {
			return err
		}
		if !runtime.Running || runtime.State != "running" {
			return cluster.ErrLiveMigrationNotReady
		}
		switch migration.Status {
		case "", "none", "failed", "cancelled":
			return nil
		default:
			return cluster.ErrLiveMigrationNotReady
		}
	})
	return peer, err
}
