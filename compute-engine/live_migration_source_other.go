//go:build !linux

package compute

import (
	"context"
	"errors"

	"virtualization-platform/cluster-engine"
)

func FenceLiveMigrationSource(context.Context, LiveMigrationSourceFenceRequest) (cluster.FenceProof, error) {
	return cluster.FenceProof{}, errors.New("live migration source fencing requires Linux")
}
