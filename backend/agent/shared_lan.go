package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"virtualization-platform/network-engine"
)

const sharedLANOperationTimeout = 95 * time.Second

type SharedLANApply struct {
	VLAN     uint16 `json:"vlan"`
	Revision string `json:"revision"`
}

func (input SharedLANApply) Valid() bool {
	return input.VLAN >= 2 && input.VLAN <= network.MaxVLAN && network.ValidRevision(input.Revision)
}

type SharedLANOperations struct {
	Status   func(context.Context, string, struct{}) (network.SharedLANState, error)
	Preview  func(context.Context, string, uint16) (network.SharedLANPlan, error)
	Apply    func(context.Context, string, SharedLANApply) (network.SharedLANState, error)
	Confirm  func(context.Context, string, struct{}) (network.SharedLANState, error)
	Rollback func(context.Context, string, struct{}) (network.SharedLANState, error)
}

func sharedLANController(handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !verifiedControllerTLS(r) {
			writeVM(w, http.StatusForbidden, VMError{Code: "shared_lan_mtls_required"})
			return
		}
		handler(w, r)
	}
}

func (Linux) SharedLANStatus(ctx context.Context, _ string, _ struct{}) (network.SharedLANState, error) {
	return network.GetSharedLANState(ctx)
}

func (Linux) PlanSharedLAN(ctx context.Context, _ string, vlan uint16) (network.SharedLANPlan, error) {
	if err := portGroupHostReady(ctx); err != nil {
		return network.SharedLANPlan{}, err
	}
	plan, err := network.PreviewSharedLAN(ctx, vlan)
	if errors.Is(err, network.ErrSharedLANConfiguration) {
		return network.SharedLANPlan{}, VMError{Code: "shared_lan_profile_unsupported"}
	}
	return plan, guestUplinkError(err)
}

func (Linux) ApplySharedLAN(ctx context.Context, _ string, input SharedLANApply) (network.SharedLANState, error) {
	if err := portGroupHostReady(ctx); err != nil {
		return network.SharedLANState{}, err
	}
	return runSharedLANMutation("apply", "--vlan", strconv.Itoa(int(input.VLAN)), "--revision", input.Revision)
}

func (Linux) ConfirmSharedLAN(_ context.Context, id string, _ struct{}) (network.SharedLANState, error) {
	return runSharedLANMutation("confirm", id)
}

func (Linux) RollbackSharedLAN(_ context.Context, id string, _ struct{}) (network.SharedLANState, error) {
	return runSharedLANMutation("rollback", id)
}

func runSharedLANMutation(args ...string) (network.SharedLANState, error) {
	// The link can go down during activation and rollback. A closed HTTP
	// connection must leave the local change and its watchdog running.
	ctx, cancel := context.WithTimeout(context.Background(), sharedLANOperationTimeout)
	defer cancel()
	output, _, err := runLocalSystemService(ctx, defaultNodeUpdateTransactions, nil, 90*time.Second,
		&systemServiceSandbox{hostNetwork: true, resultLimit: 16 << 10},
		"/usr/lib/bbhyper/bbhyper-compute", append([]string{"network", "shared-lan"}, args...)...)
	if err != nil {
		return network.SharedLANState{}, VMError{Code: "shared_lan_observe_status"}
	}
	var result network.SharedLANState
	if err := json.Unmarshal(output, &result); err != nil || !result.Valid() {
		return network.SharedLANState{}, ErrProtocol
	}
	return result, nil
}

func (c *Client) SharedLANStatus(ctx context.Context, agentID string) (network.SharedLANState, error) {
	return c.getSharedLANState(ctx, agentID, agentID, "status", struct{}{}, false)
}

func (c *Client) PlanSharedLAN(ctx context.Context, agentID string, vlan uint16) (network.SharedLANPlan, error) {
	if !ValidID(agentID) || vlan < 2 || vlan > network.MaxVLAN {
		return network.SharedLANPlan{}, VMError{Code: "invalid_shared_lan"}
	}
	var result network.SharedLANPlan
	if err := c.jsonOperationLimit(ctx, agentID, "/v1/network/shared-lan/"+agentID+"/preview", vlan, &result, 16<<10); err != nil {
		return network.SharedLANPlan{}, err
	}
	if !result.Valid() || result.PortGroup.VLAN != vlan {
		return network.SharedLANPlan{}, ErrProtocol
	}
	return result, nil
}

func (c *Client) ApplySharedLAN(ctx context.Context, agentID string, input SharedLANApply) (network.SharedLANState, error) {
	if !input.Valid() {
		return network.SharedLANState{}, VMError{Code: "invalid_shared_lan"}
	}
	result, err := c.getSharedLANState(ctx, agentID, agentID, "apply", input, true)
	if err == nil && (result.Plan == nil || result.Plan.PortGroup.VLAN != input.VLAN || result.Plan.Revision != input.Revision) {
		return network.SharedLANState{}, ErrProtocol
	}
	return result, err
}

func (c *Client) ConfirmSharedLAN(ctx context.Context, agentID, id string) (network.SharedLANState, error) {
	return c.finishSharedLAN(ctx, agentID, id, "confirm", "confirmed")
}

func (c *Client) RollbackSharedLAN(ctx context.Context, agentID, id string) (network.SharedLANState, error) {
	return c.finishSharedLAN(ctx, agentID, id, "rollback", "rolled_back")
}

func (c *Client) finishSharedLAN(ctx context.Context, agentID, id, command, status string) (network.SharedLANState, error) {
	result, err := c.getSharedLANState(ctx, agentID, id, command, struct{}{}, true)
	if err == nil && (result.ID != id || result.Status != status) {
		return network.SharedLANState{}, ErrProtocol
	}
	return result, err
}

func (c *Client) getSharedLANState(ctx context.Context, agentID, id, command string, input any, wait bool) (network.SharedLANState, error) {
	if !ValidID(agentID) || !ValidID(id) {
		return network.SharedLANState{}, VMError{Code: "invalid_shared_lan"}
	}
	request, err := c.operationRequest(ctx, agentID, "/v1/network/shared-lan/"+id+"/"+command, input)
	if err != nil {
		return network.SharedLANState{}, err
	}
	client := c.client
	if wait {
		client = c.longClient(sharedLANOperationTimeout)
		defer client.CloseIdleConnections()
	}
	var result network.SharedLANState
	if err := requestJSON(client, request, &result, 16<<10); err != nil {
		return network.SharedLANState{}, err
	}
	if !result.Valid() {
		return network.SharedLANState{}, ErrProtocol
	}
	return result, nil
}
