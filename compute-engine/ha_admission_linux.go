//go:build linux

package compute

import (
	"context"

	"virtualization-platform/cluster-engine"
)

func ChangeLocalHAAdmission(ctx context.Context, request cluster.HAAdmissionChange) (cluster.HAAdmission, error) {
	node, err := localOwnershipNode()
	if err != nil {
		return cluster.HAAdmission{}, err
	}
	return cluster.ChangeHostHAAdmission(ctx, node.NodeID, request)
}

func ObserveLocalHAAdmission(ctx context.Context, clusterID string) (cluster.HAAdmissionStatus, error) {
	node, err := localOwnershipNode()
	if err != nil {
		return cluster.HAAdmissionStatus{}, err
	}
	return cluster.ObserveHostHAAdmission(ctx, node.NodeID, clusterID)
}
