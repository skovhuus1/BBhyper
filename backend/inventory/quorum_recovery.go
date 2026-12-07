package inventory

import (
	"context"
	"time"

	"virtualization-platform/backend/agent"
)

type QuorumRecovery struct {
	State     string             `json:"state"`
	ClusterID string             `json:"clusterId,omitempty"`
	Total     int                `json:"total"`
	Verified  int                `json:"verified"`
	Staged    int                `json:"staged"`
	Unlisted  int                `json:"unlisted"`
	VMs       []QuorumRecoveryVM `json:"vms"`
}

type QuorumRecoveryVM struct {
	ID          string    `json:"vmId"`
	Name        string    `json:"name"`
	State       string    `json:"state"`
	OwnerHostID string    `json:"ownerHostId,omitempty"`
	OwnerName   string    `json:"ownerName,omitempty"`
	CanVerify   bool      `json:"canVerify"`
	VerifiedAt  time.Time `json:"verifiedAt,omitzero"`
}

func (s *Service) QuorumRecovery(ctx context.Context, organizationID, host string) (QuorumRecovery, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, organizationID, host)
	if err != nil {
		return QuorumRecovery{}, err
	}
	defer client.Close()
	report, err := client.QuorumRecovery(ctx, agentID)
	if err != nil {
		return QuorumRecovery{}, err
	}
	result := QuorumRecovery{State: report.State, ClusterID: report.ClusterID, Total: report.Total, Verified: report.Verified,
		Staged: report.Staged, VMs: make([]QuorumRecoveryVM, 0), Unlisted: report.Total}
	if len(report.VMs) == 0 {
		return result, nil
	}
	ids := make([]string, 0, len(report.VMs))
	nodes := make([]string, 0, len(report.VMs))
	for _, vm := range report.VMs {
		ids = append(ids, vm.ID)
		if vm.Owner != "" {
			nodes = append(nodes, vm.Owner)
		}
	}
	// A restored quorum can contain records the current management database
	// cannot associate with this organization. Expose only aggregate counts
	// for those records and use historical VM names where the database has them.
	rows, err := s.db.Query(ctx, `SELECT DISTINCT ON (r.external_id) r.external_id,COALESCE(r.observed_state->>'name','')
		FROM host_resources r JOIN host_connections h ON h.id=r.host_id
		WHERE h.organization_id=$1 AND r.kind='vm' AND r.external_id=ANY($2::text[])
		ORDER BY r.external_id,r.present DESC,r.observation_valid DESC,r.observed_at DESC,h.id`, organizationID, ids)
	if err != nil {
		return QuorumRecovery{}, err
	}
	defer rows.Close()
	names := make(map[string]string, len(ids))
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return QuorumRecovery{}, err
		}
		names[id] = name
	}
	if err := rows.Err(); err != nil {
		return QuorumRecovery{}, err
	}
	owners, err := s.db.Query(ctx, `SELECT h.agent_id::text,h.id::text,h.name,h.status,
			ARRAY(SELECT r.external_id FROM host_resources r WHERE r.host_id=h.id AND r.kind='vm' AND r.present AND r.observation_valid
				AND r.external_id=ANY($3::text[])) FROM host_connections h
		WHERE h.organization_id=$1 AND h.agent_id=ANY($2::uuid[])`, organizationID, nodes, ids)
	if err != nil {
		return QuorumRecovery{}, err
	}
	defer owners.Close()
	type owner struct {
		id, name, status string
		current          []string
	}
	byNode := make(map[string]owner)
	for owners.Next() {
		var node string
		var found owner
		if err := owners.Scan(&node, &found.id, &found.name, &found.status, &found.current); err != nil {
			return QuorumRecovery{}, err
		}
		byNode[node] = found
	}
	if err := owners.Err(); err != nil {
		return QuorumRecovery{}, err
	}
	for _, vm := range report.VMs {
		name, visible := names[vm.ID]
		if !visible {
			continue
		}
		host := byNode[vm.Owner]
		item := QuorumRecoveryVM{ID: vm.ID, Name: name, State: vm.State, OwnerHostID: host.id, OwnerName: host.name,
			VerifiedAt: vm.VerifiedAt}
		if report.State == "recovering" && (vm.State == "awaiting-verification" || vm.State == "verified") && host.status == "reachable" {
			for _, id := range host.current {
				if id == vm.ID {
					item.CanVerify = true
					break
				}
			}
		}
		result.VMs = append(result.VMs, item)
	}
	result.Unlisted = result.Total - len(result.VMs)
	return result, nil
}

func (s *Service) VerifyQuorumRecovery(ctx context.Context, organizationID, host string,
	request agent.RecoveryVerificationRequest) (agent.RecoveryVerificationReceipt, error) {
	if !request.Valid() {
		return agent.RecoveryVerificationReceipt{}, agent.VMError{Code: "invalid_quorum_recovery"}
	}
	var found bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM host_resources r JOIN host_connections h ON h.id=r.host_id
		WHERE h.organization_id=$1 AND h.id=$2 AND r.kind='vm' AND r.external_id=$3 AND r.present AND r.observation_valid)`,
		organizationID, host, request.VMID).Scan(&found)
	if err != nil {
		return agent.RecoveryVerificationReceipt{}, err
	}
	if !found {
		return agent.RecoveryVerificationReceipt{}, agent.VMError{Code: "quorum_recovery_vm_unavailable"}
	}
	client, agentID, err := s.connectAgent(ctx, s.db, organizationID, host)
	if err != nil {
		return agent.RecoveryVerificationReceipt{}, err
	}
	defer client.Close()
	return client.VerifyQuorumRecovery(ctx, agentID, request)
}
