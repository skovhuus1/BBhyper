//go:build linux

package cluster

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
	"go.uber.org/zap"
)

// WriteHostQuorumSnapshot streams a native etcd snapshot from the current
// authenticated leader. An election during capture invalidates the snapshot.
func WriteHostQuorumSnapshot(ctx context.Context, directory, nodeID string, output io.Writer) error {
	if os.Geteuid() != 0 || !uuidPattern.MatchString(nodeID) {
		return ErrHostMembershipDisabled
	}
	config, err := hostQuorumManagement(filepath.Join(directory, "ownership"),
		filepath.Join(directory, "quorum-admin"), nodeID, "")
	if err != nil {
		return err
	}
	return writeQuorumSnapshot(ctx, config, output)
}

func writeQuorumSnapshot(ctx context.Context, config OwnershipConnection, output io.Writer) error {
	config.logger = zap.NewNop()
	for _, endpoint := range config.Endpoints {
		single := config
		single.Endpoints = []string{endpoint}
		access := confirmQuorumEndpoint(ctx, single)
		if access.state == QuorumAuthorizationDisabled || access.state == QuorumConfirmed && !access.admin {
			return ErrMembershipAuthorization
		}
		if access.state != QuorumConfirmed {
			continue
		}
		client, err := newQuorumClient(single)
		if err != nil {
			return err
		}
		leader, err := quorumSnapshotLeader(ctx, client, endpoint, config.ClusterID)
		if err != nil || leader.RaftTerm != access.term {
			_ = client.Close()
			continue
		}
		defer client.Close()
		return streamQuorumSnapshot(ctx, client, endpoint, leader, output)
	}
	return fmt.Errorf("%w: authenticated quorum leader unavailable for metadata snapshot", ErrConsensusUnavailable)
}

func quorumSnapshotLeader(ctx context.Context, client *clientv3.Client, endpoint string, clusterID uint64) (*clientv3.StatusResponse, error) {
	probe, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	status, err := client.Status(probe, endpoint)
	if err != nil {
		return nil, err
	}
	if status.Header == nil || status.Header.ClusterId != clusterID {
		return nil, ErrConsensusIdentity
	}
	if status.Leader == 0 || status.Header.MemberId != status.Leader || status.IsLearner || status.RaftTerm == 0 {
		return nil, ErrConsensusUnavailable
	}
	return status, nil
}

func streamQuorumSnapshot(ctx context.Context, client *clientv3.Client, endpoint string,
	leader *clientv3.StatusResponse, output io.Writer) error {
	stream, err := client.Snapshot(ctx)
	if err != nil {
		return err
	}
	defer stream.Close()
	if _, err := io.Copy(output, stream); err != nil {
		return err
	}

	// Verify linearizable access again before publication. Older etcd releases
	// do not identify the member in each snapshot response.
	after, err := quorumSnapshotLeader(ctx, client, endpoint, leader.Header.ClusterId)
	if err != nil || after.Leader != leader.Leader || after.RaftTerm != leader.RaftTerm {
		return fmt.Errorf("%w: leadership changed during metadata snapshot", ErrConsensusUnavailable)
	}
	probe, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	confirmed, err := client.Get(probe, ownershipPrefix, clientv3.WithCountOnly())
	if err != nil {
		return fmt.Errorf("%w: confirm snapshot quorum: %w", ErrConsensusUnavailable, err)
	}
	if confirmed.Header == nil || confirmed.Header.ClusterId != leader.Header.ClusterId ||
		confirmed.Header.MemberId != leader.Leader || confirmed.Header.RaftTerm != leader.RaftTerm {
		return fmt.Errorf("%w: leadership changed during metadata snapshot", ErrConsensusUnavailable)
	}
	return nil
}
