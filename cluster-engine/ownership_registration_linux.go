//go:build linux

package cluster

import (
	"context"
	"errors"
	"os"
)

// RegisterHostVMOwnership records the first owner using the local administrative
// identity, bound to the same quorum as the enrolled host. The local definition
// must require that exact claim before quorum can grant it.
func RegisterHostVMOwnership(ctx context.Context, claim Claim, protect func() error) error {
	if os.Geteuid() != 0 || !claim.Valid() || claim.Generation != 1 || protect == nil {
		return ErrOwnershipConflict
	}
	config, err := hostQuorumManagement(hostQuorumObserverDir, hostQuorumAdminDir, claim.Owner.NodeID, claim.VM.ClusterID)
	if err != nil {
		return err
	}
	observer, err := readHostOwnership(hostQuorumObserverDir, claim.VM.ClusterID)
	if err != nil {
		return err
	}
	read, closeObserver, err := OpenOwnershipStore(ctx, observer)
	if err != nil {
		return err
	}
	defer closeObserver()
	if _, err := read.Observe(ctx, claim.VM); err != nil && !errors.Is(err, ErrOwnershipMissing) {
		return err
	}
	client, err := openAuthorizedQuorum(ctx, config, true)
	if err != nil {
		return err
	}
	defer client.Close()
	return newOwnershipStore(client, config.ClusterID).registerInitialOwner(ctx, claim, nil, protect)
}

// ConfirmHostVMOwnershipRegistration uses the host's read identity. Only
// the management controller can publish the resulting first owner.
func ConfirmHostVMOwnershipRegistration(ctx context.Context, claim Claim) error {
	if os.Geteuid() != 0 || !claim.Valid() || claim.Generation != 1 {
		return ErrOwnershipConflict
	}
	config, err := readHostOwnership(hostQuorumObserverDir, claim.VM.ClusterID)
	if err != nil {
		return err
	}
	store, closeStore, err := OpenOwnershipStore(ctx, config)
	if err != nil {
		return err
	}
	defer closeStore()
	boot, _, err := store.registrationBoot(ctx, claim.VM, claim.Owner.NodeID)
	if err != nil {
		return err
	}
	if boot != claim.Owner {
		return ErrLiveMigrationSourceBootUnconfirmed
	}
	_, _, err = store.readInitialOwner(ctx, claim)
	return err
}
