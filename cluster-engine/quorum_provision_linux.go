//go:build linux

package cluster

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// RunQuorumProvision delegates to Compute through PID 1 and passes the
// request on stdin.
func RunQuorumProvision(ctx context.Context, request QuorumProvisionRequest) (QuorumProvisionResult, error) {
	return runQuorumProvision(ctx, "/usr/lib/bbhyper/bbhyper-compute", request)
}

func runQuorumProvision(ctx context.Context, compute string, request QuorumProvisionRequest) (QuorumProvisionResult, error) {
	var result QuorumProvisionResult
	if !request.Valid() {
		return QuorumProvisionResult{}, ErrQuorumNodeConfiguration
	}
	if err := runQuorumHelper(ctx, compute, "provision", request, &result, MaxQuorumProvision); err != nil {
		return QuorumProvisionResult{}, err
	}
	if !result.ValidFor(request) {
		return QuorumProvisionResult{}, errQuorumProvisionReceipt
	}
	return result, nil
}

func runQuorumHelper(ctx context.Context, compute, action string, input, result any, limit int) error {
	body, err := json.Marshal(input)
	if err != nil || len(body) > limit {
		return ErrQuorumNodeConfiguration
	}
	defer clear(body)
	args := []string{"--quiet", "--wait", "--pipe", "--collect",
		"-p", "Type=oneshot", "-p", "TimeoutStartSec=45s", "-p", "ProtectSystem=strict", "-p", "ProtectHome=yes",
		"-p", "UMask=0077", "-p", "NoNewPrivileges=yes"}
	if action == "request-certificates" {
		args = append(args, "-p", "ReadWritePaths=/etc/bbhyper", "-p", "PrivateNetwork=yes", "-p", "RestrictAddressFamilies=AF_UNIX")
	} else {
		args = append(args, "-p", "ReadWritePaths=/etc/bbhyper /etc/systemd/system", "-p", "RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6")
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/systemd-run", append(args, "--", compute, "quorum-node", action)...)
	cmd.Stdin = bytes.NewReader(body)
	output, err := cmd.Output()
	if err != nil || len(output) > MaxQuorumCSR {
		return errQuorumProvisionReceipt
	}
	decoder := json.NewDecoder(bytes.NewReader(output))
	decoder.DisallowUnknownFields()
	if decoder.Decode(result) != nil || decoder.Decode(new(any)) != io.EOF {
		return errQuorumProvisionReceipt
	}
	return nil
}

func ProvisionQuorumNode(ctx context.Context, nodeID string, request QuorumProvisionRequest) QuorumProvisionResult {
	bundle := request.Bundle
	result := QuorumProvisionResult{MemberID: request.MemberID, NodeID: bundle.Node.NodeID, ClusterID: bundle.Node.ClusterID}
	if !request.Valid() || nodeID != bundle.Node.NodeID {
		result.ErrorCode = "quorum_provision_invalid"
		return result
	}
	bundle, ref, replay, err := resolveQuorumProvisionKeys(request)
	if err != nil {
		result.ErrorCode = "quorum_provision_unconfirmed"
		if errors.Is(err, ErrQuorumNodeConfiguration) || errors.Is(err, os.ErrNotExist) {
			result.ErrorCode = "quorum_provision_invalid"
		}
		return result
	}
	defer bundle.Clear()
	var enrollment OwnershipConnection
	if replay {
		enrollment, err = readHostOwnership(hostQuorumObserverDir, bundle.Node.ClusterID)
		if err != nil || enrollment.ClusterID != bundle.Ownership.EtcdCluster {
			result.ErrorCode = "quorum_provision_unconfirmed"
			return result
		}
		observer, _ := pem.Decode(bundle.Ownership.Client)
		if observer == nil || !bytes.Equal(observer.Bytes, enrollment.ClientCert.Certificate[0]) {
			result.ErrorCode = "quorum_provision_invalid"
			return result
		}
	} else {
		enrollment, err = enrollmentConnection(bundle.Ownership)
		if err != nil {
			result.ErrorCode = "quorum_provision_invalid"
			return result
		}
	}
	err = configureQuorumNode(ctx, nodeID, bundle.Node, ref, func(ctx context.Context, configured bool) ([]QuorumPeer, error) {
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
		if !replay {
			mode := preserveEnrollment
			if ref != nil {
				mode = preserveMatchingEnrollment
			}
			if err := installOwnershipEnrollment(ctx, filepath.Dir(hostQuorumObserverDir), nodeID, bundle.Ownership, mode); err != nil {
				return nil, err
			}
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
			if err := removeQuorumCSR(ref); err != nil {
				result.ErrorCode = "quorum_provision_unconfirmed"
				return result
			}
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
