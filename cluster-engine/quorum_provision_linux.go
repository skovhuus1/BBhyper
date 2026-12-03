//go:build linux

package cluster

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"time"
)

// RunQuorumProvision sends the private request to the fixed Compute helper
// through PID 1 without putting private material in argv or the journal.
func RunQuorumProvision(ctx context.Context, request QuorumProvisionRequest) (QuorumProvisionResult, error) {
	return runQuorumProvision(ctx, "/usr/lib/bbhyper/bbhyper-compute", request)
}

func runQuorumProvision(ctx context.Context, compute string, request QuorumProvisionRequest) (QuorumProvisionResult, error) {
	private, err := json.Marshal(request)
	if err != nil || len(private) > MaxQuorumProvision {
		return QuorumProvisionResult{}, ErrQuorumNodeConfiguration
	}
	defer clear(private)
	cmd := exec.CommandContext(ctx, "/usr/bin/systemd-run", "--quiet", "--wait", "--pipe", "--collect",
		"-p", "Type=oneshot", "-p", "TimeoutStartSec=45s", "-p", "ProtectSystem=strict", "-p", "ProtectHome=yes",
		"-p", "ReadWritePaths=/etc/bbhyper /etc/systemd/system", "-p", "UMask=0077",
		"-p", "NoNewPrivileges=yes", "-p", "RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6",
		"--", compute, "quorum-node", "provision")
	cmd.Stdin = bytes.NewReader(private)
	output, err := cmd.Output()
	if err != nil {
		return QuorumProvisionResult{}, errQuorumProvisionReceipt
	}
	var result QuorumProvisionResult
	decoder := json.NewDecoder(bytes.NewReader(output))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&result) != nil || decoder.Decode(new(any)) != io.EOF || !result.ValidFor(request) {
		return QuorumProvisionResult{}, errQuorumProvisionReceipt
	}
	return result, nil
}

func ProvisionQuorumNode(ctx context.Context, nodeID string, request QuorumProvisionRequest) QuorumProvisionResult {
	bundle := request.Bundle
	result := QuorumProvisionResult{MemberID: request.MemberID, NodeID: bundle.Node.NodeID, ClusterID: bundle.Node.ClusterID}
	if !request.Valid() || nodeID != bundle.Node.NodeID {
		result.ErrorCode = "quorum_provision_invalid"
		return result
	}
	enrollment, err := enrollmentConnection(bundle.Ownership)
	if err != nil {
		result.ErrorCode = "quorum_provision_invalid"
		return result
	}
	err = configureQuorumNode(ctx, nodeID, bundle.Node, func(ctx context.Context, configured bool) ([]QuorumPeer, error) {
		access := confirmQuorumRead(ctx, enrollment)
		if access.state == QuorumAuthorizationDisabled || access.admin {
			return nil, ErrMembershipAuthorization
		}
		if access.state != QuorumConfirmed {
			return nil, ErrConsensusUnavailable
		}
		peers, err := verifiedJoinPeers(ctx, enrollment, bundle.Node, request.MemberID, configured)
		if err != nil {
			return nil, err
		}
		if err := installOwnershipEnrollment(ctx, filepath.Dir(hostQuorumObserverDir), nodeID, bundle.Ownership, true); err != nil {
			return nil, err
		}
		return peers, nil
	})
	switch {
	case errors.Is(err, ErrQuorumRuntimeMissing):
		result.ErrorCode = "quorum_provision_runtime"
	case errors.Is(err, ErrQuorumNodeConfiguration), errors.Is(err, ErrOwnershipConfiguration),
		errors.Is(err, ErrMembershipAuthorization), errors.Is(err, ErrConsensusIdentity):
		result.ErrorCode = "quorum_provision_invalid"
	case err != nil:
		result.ErrorCode = "quorum_provision_unconfirmed"
	default:
		if err := awaitProvisionedMember(ctx, request); err == nil {
			result.Ready = true
		} else if errors.Is(err, ErrConsensusIdentity) {
			result.ErrorCode = "quorum_provision_invalid"
		}
	}
	return result
}

func awaitProvisionedMember(ctx context.Context, request QuorumProvisionRequest) error {
	bundle := request.Bundle.Node
	identity, err := readHostOwnership(hostQuorumObserverDir, bundle.ClusterID)
	if err != nil {
		return err
	}
	if identity.ClusterID != request.Bundle.Ownership.EtcdCluster {
		return ErrConsensusIdentity
	}
	client, err := newQuorumClient(identity)
	if err != nil {
		return err
	}
	defer client.Close()
	expected, _ := membershipID(request.MemberID)
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	poll := time.NewTicker(400 * time.Millisecond)
	defer poll.Stop()
	for {
		if exec.CommandContext(ctx, "/usr/bin/systemctl", "is-active", "--quiet", quorumService).Run() == nil {
			probe, stop := context.WithTimeout(ctx, 1200*time.Millisecond)
			status, err := client.Status(probe, bundle.ClientURL)
			stop()
			if err == nil {
				if status.Header == nil || status.Header.ClusterId != identity.ClusterID || status.Header.MemberId != expected {
					return ErrConsensusIdentity
				}
				return nil
			}
		}
		select {
		case <-poll.C:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
