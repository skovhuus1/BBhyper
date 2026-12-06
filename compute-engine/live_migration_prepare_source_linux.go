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
			if d.NestedVirtualization {
				return ErrLiveMigrationCPUUnsupported
			}
			uplinks, err := checkLiveMigrationGuestNetwork(ctx, d, 0)
			if err != nil {
				return err
			}
			request, cpu, err := captureLiveMigrationSource(ctx, input, DefinitionsDir, socket, unit, d.VCPUs)
			if err != nil {
				return err
			}
			source = LiveMigrationSource{Request: request, Definition: d, CPU: cpu, GuestUplinkSlots: uplinks}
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
			if d.NestedVirtualization {
				return ErrLiveMigrationCPUUnsupported
			}
			uplinks, err := checkLiveMigrationGuestNetwork(ctx, d, 0)
			if err != nil {
				return err
			}
			unit, request, err := readLiveMigrationSourceRuntime(ctx, input, unitName, nil)
			if err != nil {
				return err
			}
			_, cpu, err := inspectLiveMigrationSourceQMP(ctx, socket, unit, 0, d.VCPUs)
			if err != nil {
				return err
			}
			source = LiveMigrationSource{Request: request, Definition: d, CPU: cpu, GuestUplinkSlots: uplinks}
			return nil
		})
	return source, err
}

func liveMigrationSourcePreparationName(move cluster.Handoff) string {
	return ".live-source-preparation-" + move.Previous.VM.ID + "-" + move.ID + ".json"
}

func captureLiveMigrationSource(ctx context.Context, input LiveMigrationPreparation, journal, socket, unitName string, vcpus uint) (LiveMigrationVMRequest, LiveMigrationCPU, error) {
	var empty LiveMigrationVMRequest
	var noCPU LiveMigrationCPU
	if !input.Valid() || !trustedLiveMigrationJournal(journal) {
		return empty, noCPU, cluster.ErrOwnershipConflict
	}
	name := liveMigrationSourcePreparationName(input.Handoff)
	var saved liveMigrationSourceRecord
	err := readPrivateJobRecord(journal, name, &saved)
	retrying := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return empty, noCPU, err
	}
	var prior *liveMigrationSourceRecord
	if retrying {
		prior = &saved
	}
	unit, request, err := readLiveMigrationSourceRuntime(ctx, input, unitName, prior)
	if err != nil {
		return empty, noCPU, err
	}
	peer, cpu, err := inspectLiveMigrationSourceQMP(ctx, socket, unit, saved.PID, vcpus)
	if err != nil {
		return empty, noCPU, err
	}
	if retrying {
		if saved.CPU != noCPU && saved.CPU != cpu {
			return empty, noCPU, ErrLiveMigrationCPUMismatch
		}
		if err := SyncDefinitions(journal); err != nil {
			return empty, noCPU, err
		}
	} else if err := writePrivateJobRecord(journal, name, liveMigrationSourceRecord{Request: request, Group: unit.group, PID: peer, CPU: cpu}); err != nil {
		return empty, noCPU, err
	}
	return request, cpu, nil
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

func inspectLiveMigrationSourceQMP(ctx context.Context, socket string, unit liveMigrationUnit, previousPID int32, vcpus uint) (int32, LiveMigrationCPU, error) {
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var peer int32
	var cpu LiveMigrationCPU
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
			cpu, err = inspectLiveMigrationCPU(monitor, vcpus)
			return err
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
			cpu, err = inspectLiveMigrationCPU(monitor, vcpus)
			return err
		default:
			return cluster.ErrLiveMigrationNotReady
		}
	})
	return peer, cpu, err
}
