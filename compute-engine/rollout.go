package compute

import "virtualization-platform/cluster-engine"

// RolloutMove is a single cooperative cold handoff. No command supplies a
// filename, a VM definition or a quorum endpoint.
type RolloutMove struct {
	Phase     string          `json:"phase"`
	Operation string          `json:"operation"`
	VM        cluster.VM      `json:"vm"`
	Source    string          `json:"source"`
	Target    string          `json:"target"`
	Move      cluster.Handoff `json:"move"`
	Revision  string          `json:"revision"`
	Challenge string          `json:"challenge"`
}

func (r RolloutMove) Valid() bool {
	if !ValidID(r.Operation) || !ValidID(r.VM.ID) || !ValidID(r.VM.ClusterID) || !ValidID(r.Source) || !ValidID(r.Target) || r.Source == r.Target {
		return false
	}
	if r.Phase == "prepare" {
		return r.Move == (cluster.Handoff{}) && r.Revision == "" && r.Challenge == ""
	}
	m := r.Move
	return (r.Phase == "inspect" || r.Phase == "release" || r.Phase == "activate" || r.Phase == "verify") && m.ID == r.Operation && m.Previous.Valid() && m.Previous.VM == r.VM && m.Previous.Owner.NodeID == r.Source && m.Destination.NodeID == r.Target && ValidID(m.Destination.BootID) && m.HAApproval == "" && !m.HAAutomatic && !m.HAPlacement && ValidMediaDigest(r.Revision) && ValidMediaDigest(r.Challenge)
}

func (r RolloutMove) Matches(out RolloutMove) bool {
	if !r.Valid() || !out.Valid() {
		return false
	}
	if r.Phase != "prepare" {
		return out == r
	}
	return out.Phase == "release" && r.Operation == out.Operation && r.Source == out.Source && r.Target == out.Target && r.VM == out.VM
}
