//go:build linux

package compute

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"virtualization-platform/cluster-engine"
)

// FenceLiveMigrationSourceWithDisk retires the exact paused source after its
// disk seal and the receiver's independently signed confirmation.
func FenceLiveMigrationSourceWithDisk(ctx context.Context, input LiveMigrationDiskFence) (cluster.FenceProof, error) {
	if !input.Valid() {
		return cluster.FenceProof{}, cluster.ErrOwnershipConflict
	}
	vm := input.Plan.Stream.Local
	err := withAuthorizedLiveMigrationSource(ctx, vm, cluster.ConfirmHostLiveMigrationCutover, func(socket, unit string) error {
		if err := authorizeLiveMigrationDiskFence(DefinitionsDir, input); err != nil {
			return err
		}
		if err := retireLiveMigrationSource(ctx, vm, DefinitionsDir, socket, unit); err != nil {
			return err
		}
		return clearLiveMigrationTransport(vm.Handoff, false)
	})
	if err != nil {
		return cluster.FenceProof{}, fmt.Errorf("%w: %w", ErrLiveMigrationSource, err)
	}
	return liveMigrationFenceProof(vm), nil
}

func liveMigrationDiskFenceName(operation string) string {
	return ".live-disk-fence-" + operation + ".json"
}

func authorizeLiveMigrationDiskFence(journal string, input LiveMigrationDiskFence) error {
	if !input.Valid() || !trustedLiveMigrationJournal(journal) {
		return cluster.ErrOwnershipConflict
	}
	vm := input.Plan.Stream.Local
	payload, _ := json.Marshal(input)
	expected := sha256.Sum256(payload)
	name := liveMigrationDiskFenceName(vm.Handoff.ID)
	var accepted [sha256.Size]byte
	err := readPrivateJobRecord(journal, name, &accepted)
	switch {
	case err == nil:
		if accepted != expected {
			return cluster.ErrOwnershipConflict
		}
		return SyncDefinitions(journal)
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	var source liveMigrationDiskSourceRecord
	if err := readPrivateJobRecord(journal, liveMigrationDiskSourceName(vm.Handoff.ID), &source); err != nil {
		return err
	}
	if source.Source != vm || !source.Confirmed || source.SealState != liveMigrationDiskSealed ||
		!source.Offer.ValidFor(input.Plan) || !input.Proof.ValidFor(input.Plan) {
		return cluster.ErrLiveMigrationNotReady
	}
	// Retain the accepted receipt for replays even if the source monitor,
	// transport credentials or mirror journal disappear after it exits.
	return writePrivateJobRecord(journal, name, expected)
}
