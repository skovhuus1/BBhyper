//go:build linux

package compute

import (
	"context"

	"virtualization-platform/cluster-engine"
)

func AttestLocalQuorumIsolation(ctx context.Context, inventory, operation string) (cluster.QuorumIsolationReceipt, error) {
	node, err := localOwnershipNode()
	if err != nil {
		return cluster.QuorumIsolationReceipt{}, err
	}
	return cluster.AttestHostQuorumIsolation(ctx, inventory, fencingDirectory, operation, node)
}
