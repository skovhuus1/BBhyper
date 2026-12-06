//go:build !linux

package compute

import (
	"context"
	"errors"

	"virtualization-platform/cluster-engine"
)

func FenceLiveMigrationSource(context.Context, LiveMigrationVMRequest) (cluster.FenceProof, error) {
	return cluster.FenceProof{}, errors.New("live migration source fencing requires Linux")
}

func ActivateLiveMigrationDestination(context.Context, LiveMigrationVMRequest) (LiveMigrationActivation, error) {
	return LiveMigrationActivation{}, errors.New("live migration destination activation requires Linux")
}

func PrepareLiveMigrationDestination(context.Context, LiveMigrationTarget) (LiveMigrationVMRequest, error) {
	return LiveMigrationVMRequest{}, errors.New("live migration preparation requires Linux")
}
