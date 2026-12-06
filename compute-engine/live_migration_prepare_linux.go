//go:build linux

package compute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"virtualization-platform/cluster-engine"
)

const incomingVMPermit = "migration-incoming.permit"

func (input LiveMigrationPreparation) valid() bool {
	move := input.Handoff
	return move.LiveMigration && ValidID(move.ID) && move.Previous.Valid() &&
		ValidID(move.Destination.NodeID) && ValidID(move.Destination.BootID) &&
		move.Destination.NodeID != move.Previous.Owner.NodeID && !move.HAPlacement && !move.HAAutomatic &&
		move.HAApproval == "" && ValidMediaDigest(input.DefinitionRevision)
}

func (input LiveMigrationPreparation) matchesDefinition(d Definition) bool {
	return input.valid() && d.Clustered() && d.Ownership == input.Handoff.Previous && d.Revision() == input.DefinitionRevision
}

func incomingMigrationIntentName(id string) string { return ".migration-incoming-" + id + ".json" }

// PrepareLiveMigrationDestination stages the unchanged source VM configuration
// and starts its receiving invocation only while quorum reserves this boot.
func PrepareLiveMigrationDestination(ctx context.Context, target LiveMigrationTarget) (LiveMigrationVMRequest, error) {
	input, staged := target.Preparation, target.Definition
	if os.Geteuid() != 0 || !input.matchesDefinition(staged) || !trustedLiveMigrationJournal(DefinitionsDir) {
		return LiveMigrationVMRequest{}, ErrLiveMigrationDestination
	}
	if err := staged.Validate(); err != nil {
		return LiveMigrationVMRequest{}, err
	}
	if err := validateFailoverConfiguration(staged); err != nil {
		return LiveMigrationVMRequest{}, err
	}
	node, err := localOwnershipNode()
	if err != nil {
		return LiveMigrationVMRequest{}, err
	}
	unitName := "bbhyper-vm@" + staged.ID + ".service"
	err = WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		if err := cluster.ConfirmHostLiveMigrationPreparation(ctx, ownershipDirectory, node, input.Handoff); err != nil {
			return err
		}
		if err := verifyFailoverDestination(ctx, staged); err != nil {
			return err
		}
		current, err := Load(DefinitionsDir, staged.ID)
		if err == nil && !input.matchesDefinition(current) {
			return ErrFailoverDefinition
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		missingDefinition := errors.Is(err, os.ErrNotExist)
		var saved LiveMigrationPreparation
		name := incomingMigrationIntentName(staged.ID)
		err = readPrivateJobRecord(DefinitionsDir, name, &saved)
		if err == nil {
			if saved != input || missingDefinition {
				return ErrLiveMigrationDestination
			}
			return nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		unit, err := readLiveMigrationUnit(ctx, unitName)
		if err != nil {
			return err
		}
		if unit.pid != 0 || (unit.state != "inactive" && unit.state != "failed") {
			return ErrLiveMigrationDestination
		}
		if missingDefinition {
			if err := Save(DefinitionsDir, staged); err != nil {
				return err
			}
		}
		return writePrivateJobRecord(DefinitionsDir, name, input)
	})
	if err != nil {
		return LiveMigrationVMRequest{}, fmt.Errorf("%w: %w", ErrLiveMigrationDestination, err)
	}

	unit, err := readLiveMigrationUnit(ctx, unitName)
	if err != nil {
		return LiveMigrationVMRequest{}, err
	}
	if unit.state == "inactive" || unit.state == "failed" {
		if err := exec.CommandContext(ctx, "/usr/bin/systemctl", "start", unitName).Run(); err != nil {
			return LiveMigrationVMRequest{}, fmt.Errorf("%w: %w", ErrLiveMigrationDestination, err)
		}
	}
	return waitForIncomingMigration(ctx, staged, input, unitName)
}

func waitForIncomingMigration(ctx context.Context, d Definition, input LiveMigrationPreparation, unitName string) (LiveMigrationVMRequest, error) {
	startup, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		unit, err := readLiveMigrationUnit(startup, unitName)
		if err != nil {
			return LiveMigrationVMRequest{}, err
		}
		if unit.state == "failed" || unit.state == "inactive" || unit.state == "deactivating" {
			return LiveMigrationVMRequest{}, ErrLiveMigrationDestination
		}
		if unit.state == "active" {
			runtime := filepath.Dir(SocketPath(d.ID))
			permit, err := readIncomingMigrationPermit(d, runtime, unit.invocation)
			if err != nil {
				return LiveMigrationVMRequest{}, err
			}
			if permit.Handoff != input.Handoff || permit.DefinitionRevision != input.DefinitionRevision {
				return LiveMigrationVMRequest{}, ErrLiveMigrationDestination
			}
			state, err := State(startup, SocketPath(d.ID))
			if err == nil && state.State == "inmigrate" && !state.Running {
				return permit, nil
			}
			if err == nil && state.State != "stopped" {
				return LiveMigrationVMRequest{}, ErrLiveMigrationDestination
			}
		}
		select {
		case <-startup.Done():
			return LiveMigrationVMRequest{}, startup.Err()
		case <-ticker.C:
		}
	}
}

func authorizeIncomingMigration(ctx context.Context, d Definition, directory string, input LiveMigrationPreparation) error {
	node, err := localOwnershipNode()
	if err != nil {
		return err
	}
	if !input.matchesDefinition(d) {
		return ErrLiveMigrationDestination
	}
	if err := cluster.ConfirmHostLiveMigrationPreparation(ctx, ownershipDirectory, node, input.Handoff); err != nil {
		return err
	}
	if err := authorizeVMStartupCapacity(ctx, d, directory); err != nil {
		return err
	}
	permit := LiveMigrationVMRequest{Handoff: input.Handoff, DefinitionRevision: input.DefinitionRevision,
		Invocation: os.Getenv("INVOCATION_ID")}
	if !permit.Valid() || directory != filepath.Dir(SocketPath(d.ID)) {
		return ErrLiveMigrationDestination
	}
	data, err := json.Marshal(permit)
	if err != nil {
		return err
	}
	return writeVMRuntimePermit(directory, incomingVMPermit, data)
}

func readIncomingMigrationPermit(d Definition, directory, invocation string) (LiveMigrationVMRequest, error) {
	if directory != filepath.Dir(SocketPath(d.ID)) {
		return LiveMigrationVMRequest{}, ErrLiveMigrationDestination
	}
	file, err := readVMRuntimePermit(directory, incomingVMPermit, 4096)
	if err != nil {
		return LiveMigrationVMRequest{}, err
	}
	var permit LiveMigrationVMRequest
	if json.Unmarshal(file, &permit) != nil || !permit.Valid() || permit.Invocation != invocation ||
		!(LiveMigrationPreparation{Handoff: permit.Handoff, DefinitionRevision: permit.DefinitionRevision}).matchesDefinition(d) {
		return LiveMigrationVMRequest{}, ErrLiveMigrationDestination
	}
	return permit, nil
}

func incomingMigrationLaunch(d Definition, directory string) (bool, error) {
	_, err := readIncomingMigrationPermit(d, directory, os.Getenv("INVOCATION_ID"))
	if errors.Is(err, os.ErrNotExist) {
		return false, checkVMOwnershipPermit(d, directory)
	}
	return err == nil, err
}

func finishIncomingMigration(input LiveMigrationVMRequest) error {
	name := incomingMigrationIntentName(input.Handoff.Previous.VM.ID)
	var saved LiveMigrationPreparation
	if err := readPrivateJobRecord(DefinitionsDir, name, &saved); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return SyncDefinitions(DefinitionsDir)
		}
		return err
	}
	if saved.Handoff != input.Handoff || saved.DefinitionRevision != input.DefinitionRevision {
		return ErrLiveMigrationDestination
	}
	if err := os.Remove(filepath.Join(DefinitionsDir, name)); err != nil {
		return err
	}
	return SyncDefinitions(DefinitionsDir)
}
