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

type liveMigrationPreparationRecord struct {
	LiveMigrationPreparation
	CreatedDefinition bool   `json:"createdDefinition,omitempty"`
	StopInvocation    string `json:"stopInvocation,omitempty"`
	StopGroup         string `json:"stopGroup,omitempty"`
}

func incomingMigrationIntentName(id string) string { return ".migration-incoming-" + id + ".json" }

// InspectLiveMigrationDestination verifies the selected boot, the original
// volume, the port groups and the VM's local slot under the definition lock.
func InspectLiveMigrationDestination(ctx context.Context, target LiveMigrationTarget) error {
	input, staged := target.Preparation, target.Definition
	if os.Geteuid() != 0 || !target.Valid() || !trustedLiveMigrationJournal(DefinitionsDir) {
		return ErrLiveMigrationDestination
	}
	if err := validateFailoverConfiguration(staged); err != nil {
		return err
	}
	node, err := localOwnershipNode()
	if err != nil {
		return err
	}
	return WithDefinitionLock(ctx, DefinitionsDir, false, func() error {
		if err := cluster.ConfirmHostLiveMigrationInspection(ctx, ownershipDirectory, node, input.Handoff, true); err != nil {
			return err
		}
		if _, err := liveMigrationDefinitionMissing(staged, input); err != nil {
			return err
		}
		if err := checkUnreservedMigrationDestination(ctx, DefinitionsDir, staged.ID); err != nil {
			return err
		}
		return verifyFailoverDestination(ctx, staged)
	})
}

func checkUnreservedMigrationDestination(ctx context.Context, directory, vmID string) error {
	var pending liveMigrationPreparationRecord
	switch err := readPrivateJobRecord(directory, incomingMigrationIntentName(vmID), &pending); {
	case err == nil:
		return ErrLiveMigrationDestinationBusy
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	unit, err := readLiveMigrationUnit(ctx, "bbhyper-vm@"+vmID+".service")
	if err != nil {
		return err
	}
	if !liveMigrationDestinationIdle(unit) {
		return ErrLiveMigrationDestinationBusy
	}
	return nil
}

func liveMigrationDefinitionMissing(staged Definition, input LiveMigrationPreparation) (bool, error) {
	current, err := Load(DefinitionsDir, staged.ID)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return true, nil
	case err != nil:
		return false, err
	case !input.matchesDefinition(current):
		return false, ErrFailoverDefinition
	default:
		return false, nil
	}
}

func liveMigrationDestinationIdle(unit liveMigrationUnit) bool {
	return unit.pid == 0 && (unit.state == "inactive" || unit.state == "failed")
}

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
		missingDefinition, err := liveMigrationDefinitionMissing(staged, input)
		if err != nil {
			return err
		}
		var saved liveMigrationPreparationRecord
		name := incomingMigrationIntentName(staged.ID)
		err = readPrivateJobRecord(DefinitionsDir, name, &saved)
		newPreparation := errors.Is(err, os.ErrNotExist)
		if err == nil {
			if saved.LiveMigrationPreparation != input || saved.StopInvocation != "" || saved.StopGroup != "" ||
				(missingDefinition && !saved.CreatedDefinition) {
				return ErrLiveMigrationDestination
			}
			if !missingDefinition {
				return nil
			}
		} else if !newPreparation {
			return err
		}
		unit, err := readLiveMigrationUnit(ctx, unitName)
		if err != nil {
			return err
		}
		if !liveMigrationDestinationIdle(unit) {
			return ErrLiveMigrationDestination
		}
		if newPreparation {
			saved = liveMigrationPreparationRecord{LiveMigrationPreparation: input, CreatedDefinition: missingDefinition}
			if err := writePrivateJobRecord(DefinitionsDir, name, saved); err != nil {
				return err
			}
		}
		if missingDefinition {
			return Save(DefinitionsDir, staged)
		}
		return nil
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

func removeIncomingMigrationIntent(directory string, input LiveMigrationPreparation) error {
	name := incomingMigrationIntentName(input.Handoff.Previous.VM.ID)
	var saved liveMigrationPreparationRecord
	if err := readPrivateJobRecord(directory, name, &saved); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return SyncDefinitions(directory)
		}
		return err
	}
	if saved.LiveMigrationPreparation != input {
		return ErrLiveMigrationDestination
	}
	if err := os.Remove(filepath.Join(directory, name)); err != nil {
		return err
	}
	return SyncDefinitions(directory)
}
