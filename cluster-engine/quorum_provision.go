package cluster

import "errors"

const MaxQuorumProvision = 1 << 20

var ErrQuorumRuntimeMissing = errors.New("quorum runtime is missing")
var errQuorumProvisionReceipt = errors.New("quorum provisioning receipt could not be verified")

// QuorumProvisionBundle joins the reserved member and installs its read-only
// enrollment, while keeping the administrative credential on its own host.
type QuorumProvisionBundle struct {
	Node      QuorumNodeBundle    `json:"node"`
	Ownership OwnershipEnrollment `json:"ownership"`
}

func (b QuorumProvisionBundle) ValidFor(nodeID, clusterID, peerURL string) bool {
	return b.Node.State == QuorumJoin && b.Node.ClusterID == clusterID && b.Node.PeerURL == peerURL &&
		b.Ownership.ClusterID == clusterID && b.Ownership.NodeID == nodeID && b.Ownership.EtcdCluster != 0 &&
		validateNodeBundle(b.Node, nodeID) == nil
}

func (b *QuorumProvisionBundle) Clear() {
	clear(b.Node.PeerTLS.Key)
	clear(b.Node.ClientTLS.Key)
	clear(b.Ownership.ClientKey)
}

type QuorumProvisionRequest struct {
	MemberID string                `json:"memberId"`
	Bundle   QuorumProvisionBundle `json:"bundle"`
}

func (r QuorumProvisionRequest) Valid() bool {
	_, valid := membershipID(r.MemberID)
	return valid && r.Bundle.ValidFor(r.Bundle.Node.NodeID, r.Bundle.Node.ClusterID, r.Bundle.Node.PeerURL)
}

func (r *QuorumProvisionRequest) Clear() { r.Bundle.Clear() }

type QuorumProvisionResult struct {
	MemberID  string `json:"memberId"`
	NodeID    string `json:"nodeId"`
	ClusterID string `json:"clusterId"`
	Ready     bool   `json:"ready"`
	ErrorCode string `json:"errorCode,omitempty"`
}

func (r QuorumProvisionResult) ValidFor(request QuorumProvisionRequest) bool {
	if r.MemberID != request.MemberID || r.NodeID != request.Bundle.Node.NodeID || r.ClusterID != request.Bundle.Node.ClusterID {
		return false
	}
	switch r.ErrorCode {
	case "":
		return true
	case "quorum_provision_invalid", "quorum_provision_runtime", "quorum_provision_unconfirmed":
		return !r.Ready
	default:
		return false
	}
}
