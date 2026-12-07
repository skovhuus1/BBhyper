//go:build linux

package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"virtualization-platform/cluster-engine"
)

var ErrLiveMigrationDiscard = errors.New("the live migration preparation could not be discarded")

// DiscardLiveMigrationDestination drops the reserved receiver after quorum has
// barred cutover. It can recover a preparation whose start never returned.
func DiscardLiveMigrationDestination(ctx context.Context, input LiveMigrationPreparation) error {
	if os.Geteuid() != 0 || !input.Valid() || !trustedLiveMigrationJournal(DefinitionsDir) {
		return ErrLiveMigrationDiscard
	}
	node, err := localOwnershipNode()
	if err != nil {
		return err
	}
	vm := input.Handoff.Previous.VM.ID
	err = WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		if err := cluster.ConfirmHostLiveMigrationCancellation(ctx, ownershipDirectory, node, input.Handoff); err != nil {
			return err
		}
		if err := discardIncomingMigration(ctx, DefinitionsDir, "bbhyper-vm@"+vm+".service", input); err != nil {
			return err
		}
		if err := discardLiveMigrationDiskReservation(ctx, DefinitionsDir, input); err != nil {
			return err
		}
		return clearLiveMigrationTransport(input.Handoff, true)
	})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrLiveMigrationDiscard, err)
	}
	return nil
}

func discardIncomingMigration(ctx context.Context, directory, unitName string, input LiveMigrationPreparation) error {
	if !input.Valid() || !trustedLiveMigrationJournal(directory) {
		return ErrLiveMigrationDiscard
	}
	vm := input.Handoff.Previous.VM.ID
	name := incomingMigrationIntentName(vm)
	var saved liveMigrationPreparationRecord
	if err := readPrivateJobRecord(directory, name, &saved); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return SyncDefinitions(directory)
		}
		return err
	}
	if saved.LiveMigrationPreparation != input {
		return ErrLiveMigrationDiscard
	}
	current, err := Load(directory, vm)
	missing := errors.Is(err, os.ErrNotExist)
	switch {
	case err == nil && !input.matchesDefinition(current), missing && !saved.CreatedDefinition:
		return ErrLiveMigrationDiscard
	case err != nil && !missing:
		return err
	}
	if err := stopIncomingMigration(ctx, directory, name, unitName, current, saved); err != nil {
		return err
	}
	if saved.CreatedDefinition {
		if !missing {
			if err := os.Remove(filepath.Join(directory, vm+".json")); err != nil {
				return err
			}
		}
		// Keep the journal until removal is durable, including on a replay
		// after the definition was unlinked and the caller lost its response.
		if err := SyncDefinitions(directory); err != nil {
			return err
		}
	}
	return removeIncomingMigrationIntent(directory, input)
}

func stopIncomingMigration(ctx context.Context, directory, name, unitName string, current Definition, saved liveMigrationPreparationRecord) error {
	marked := saved.StopInvocation != "" || saved.StopGroup != ""
	if marked && (!systemdInvocationID.MatchString(saved.StopInvocation) ||
		saved.StopInvocation == "00000000000000000000000000000000" || !validLiveMigrationUnitGroup(saved.StopGroup, unitName)) {
		return ErrLiveMigrationDiscard
	}
	unit, err := readLiveMigrationUnit(ctx, unitName)
	if err != nil {
		return err
	}
	invocation, group := saved.StopInvocation, saved.StopGroup
	if !marked {
		invocation, group = unit.invocation, unit.group
		if group != "" && !validLiveMigrationUnitGroup(group, unitName) {
			return ErrLiveMigrationDiscard
		}
	}
	empty, err := liveMigrationUnitEmpty(unit, invocation, group)
	if err != nil || empty {
		return err
	}
	if marked && unit.state == "deactivating" {
		return awaitLiveMigrationUnitExit(ctx, unitName, invocation, group)
	}
	if (unit.state != "active" && unit.state != "activating") || current.ID == "" ||
		unit.group != group || !validLiveMigrationUnitGroup(group, unitName) {
		return ErrLiveMigrationDiscard
	}
	permit, err := readIncomingMigrationPermit(current, filepath.Dir(SocketPath(current.ID)), invocation)
	if err != nil {
		return err
	}
	if permit.Handoff != saved.Handoff || permit.DefinitionRevision != saved.DefinitionRevision || permit.CPU != saved.CPU ||
		permit.DestinationDisk != saved.DestinationDisk {
		return ErrLiveMigrationDiscard
	}
	if !marked {
		saved.StopInvocation, saved.StopGroup = invocation, group
		if err := savePrivateJobRecord(directory, name, saved, true); err != nil {
			return err
		}
	}
	stop, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := exec.CommandContext(stop, "/usr/bin/systemctl", "stop", unitName).Run(); err != nil {
		return err
	}
	return awaitLiveMigrationUnitExit(stop, unitName, invocation, group)
}
