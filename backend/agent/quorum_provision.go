package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"virtualization-platform/cluster-engine"
)

const QuorumProvisionTimeout = 50 * time.Second

func quorumCertificateHandler(agentID string,
	generate func(context.Context, string, cluster.QuorumKeyRequest) (cluster.QuorumCertificateRequests, error),
) http.HandlerFunc {
	handler := boundedOperationHandler(agentID, make(chan struct{}, 1), "quorum_certificate_invalid",
		generate, func(id string, input cluster.QuorumKeyRequest) bool {
			return id == agentID && input.NodeID == agentID && input.Valid()
		}, QuorumProvisionTimeout, cluster.MaxQuorumCSR)
	return func(w http.ResponseWriter, r *http.Request) {
		if !verifiedControllerTLS(r) {
			writeVM(w, http.StatusForbidden, VMError{"quorum_provision_denied"})
			return
		}
		handler(w, r)
	}
}

func (l Linux) QuorumCertificates(ctx context.Context, id string, request cluster.QuorumKeyRequest) (cluster.QuorumCertificateRequests, error) {
	if id != l.AgentID || request.NodeID != id || !request.Valid() {
		return cluster.QuorumCertificateRequests{}, VMError{"quorum_certificate_invalid"}
	}
	result, err := cluster.RequestQuorumCertificates(ctx, request)
	if err != nil {
		return cluster.QuorumCertificateRequests{}, VMError{"quorum_certificate_unavailable"}
	}
	return result, nil
}

func quorumProvisionHandler(agentID string,
	provision func(context.Context, string, cluster.QuorumProvisionRequest) (cluster.QuorumProvisionResult, error),
) http.HandlerFunc {
	handler := boundedOperationHandler(agentID, make(chan struct{}, 1), "quorum_provision_invalid",
		provision, func(id string, input cluster.QuorumProvisionRequest) bool {
			return id == agentID && input.Bundle.Node.NodeID == agentID && input.Valid()
		}, QuorumProvisionTimeout, cluster.MaxQuorumProvision)
	return func(w http.ResponseWriter, r *http.Request) {
		if !verifiedControllerTLS(r) {
			writeVM(w, http.StatusForbidden, VMError{"quorum_provision_denied"})
			return
		}
		handler(w, r)
	}
}

func (l Linux) ProvisionQuorum(ctx context.Context, id string, request cluster.QuorumProvisionRequest) (cluster.QuorumProvisionResult, error) {
	if id != l.AgentID || request.Bundle.Node.NodeID != id {
		return cluster.QuorumProvisionResult{}, VMError{"quorum_provision_invalid"}
	}
	result, err := cluster.RunQuorumProvision(ctx, request)
	if err != nil {
		return cluster.QuorumProvisionResult{}, VMError{"quorum_provision_unconfirmed"}
	}
	return result, nil
}

func (c *Client) ProvisionQuorum(ctx context.Context, agentID string, command cluster.QuorumProvisionRequest) (cluster.QuorumProvisionResult, error) {
	var result cluster.QuorumProvisionResult
	if !ValidID(agentID) || command.Bundle.Node.NodeID != agentID || !command.Valid() {
		return result, ErrProtocol
	}
	body, err := json.Marshal(command)
	if err != nil || len(body) > cluster.MaxQuorumProvision {
		return result, ErrProtocol
	}
	defer clear(body)
	ctx, cancel := context.WithTimeout(ctx, QuorumProvisionTimeout+5*time.Second)
	defer cancel()
	request, err := c.operationRequestBytes(ctx, agentID, "/v1/quorum-provision/"+agentID, body)
	if err != nil {
		return result, err
	}
	client := c.longClient(QuorumProvisionTimeout)
	defer client.CloseIdleConnections()
	if err := requestJSON(client, request, &result, 4096); err != nil {
		return cluster.QuorumProvisionResult{}, err
	}
	if !result.ValidFor(command) {
		return cluster.QuorumProvisionResult{}, ErrProtocol
	}
	return result, nil
}

func (c *Client) QuorumCertificates(ctx context.Context, agentID string, command cluster.QuorumKeyRequest) (cluster.QuorumCertificateRequests, error) {
	var result cluster.QuorumCertificateRequests
	if !ValidID(agentID) || command.NodeID != agentID || !command.Valid() {
		return result, ErrProtocol
	}
	ctx, cancel := context.WithTimeout(ctx, QuorumProvisionTimeout+5*time.Second)
	defer cancel()
	request, err := c.operationRequest(ctx, agentID, "/v1/quorum-certificates/"+agentID, command)
	if err != nil {
		return result, err
	}
	client := c.longClient(QuorumProvisionTimeout)
	defer client.CloseIdleConnections()
	if err := requestJSON(client, request, &result, cluster.MaxQuorumCSR); err != nil {
		return cluster.QuorumCertificateRequests{}, err
	}
	if !result.ValidFor(command) {
		return cluster.QuorumCertificateRequests{}, ErrProtocol
	}
	return result, nil
}
