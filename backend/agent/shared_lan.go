package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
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

type sharedLANConfirm struct {
	PanelPeer   netip.Addr `json:"panelPeer,omitzero"`
	peer        netip.Addr
	destination netip.Addr
}

type SharedLANOperations struct {
	Status   func(context.Context, string, struct{}) (network.SharedLANState, error)
	Preview  func(context.Context, string, uint16) (network.SharedLANPlan, error)
	Apply    func(context.Context, string, SharedLANApply) (network.SharedLANState, error)
	Confirm  func(context.Context, string, sharedLANConfirm) (network.SharedLANState, error)
	Rollback func(context.Context, string, struct{}) (network.SharedLANState, error)
}

func sharedLANConfirmHandler(agentID string, slot chan struct{},
	confirm func(context.Context, string, sharedLANConfirm) (network.SharedLANState, error),
) http.HandlerFunc {
	return sharedLANController(func(w http.ResponseWriter, r *http.Request) {
		remote, _ := netip.ParseAddrPort(r.RemoteAddr)
		local, _ := r.Context().Value(http.LocalAddrContextKey).(interface{ String() string })
		var destination netip.Addr
		if local != nil {
			address, _ := netip.ParseAddrPort(local.String())
			destination = address.Addr().Unmap()
		}
		handler := timedOperationHandler(agentID, slot, "invalid_shared_lan",
			func(ctx context.Context, id string, input sharedLANConfirm) (network.SharedLANState, error) {
				input.peer = remote.Addr().Unmap()
				input.destination = destination
				if input.peer.IsLoopback() && destination.IsLoopback() {
					// The authenticated controller on this appliance only forwards a peer
					// from its trusted HTTPS proxy. A loopback browser cannot confirm.
					input.peer, input.destination = input.PanelPeer, netip.Addr{}
				} else if !destination.IsGlobalUnicast() {
					return network.SharedLANState{}, VMError{Code: "shared_lan_path_unverified"}
				}
				if !input.peer.IsGlobalUnicast() || input.peer.Zone() != "" {
					return network.SharedLANState{}, VMError{Code: "shared_lan_path_unverified"}
				}
				return confirm(ctx, id, input)
			}, func(string, sharedLANConfirm) bool { return true }, sharedLANOperationTimeout)
		handler(w, r)
	})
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
	switch {
	case errors.Is(err, network.ErrSharedLANNetworkService):
		return network.SharedLANPlan{}, VMError{Code: "shared_lan_network_service"}
	case errors.Is(err, network.ErrSharedLANManagementRoute):
		return network.SharedLANPlan{}, VMError{Code: "shared_lan_management_route"}
	case errors.Is(err, network.ErrSharedLANManagementAddress):
		return network.SharedLANPlan{}, VMError{Code: "shared_lan_management_address"}
	case errors.Is(err, network.ErrSharedLANPortGroup):
		return network.SharedLANPlan{}, VMError{Code: "shared_lan_port_group"}
	case errors.Is(err, network.ErrSharedLANConfiguration):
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

func (Linux) ConfirmSharedLAN(_ context.Context, id string, input sharedLANConfirm) (network.SharedLANState, error) {
	args := []string{"confirm", "--peer", input.peer.String()}
	if input.destination.IsValid() {
		args = append(args, "--destination", input.destination.String())
	}
	return runSharedLANMutation(append(args, id)...)
}

func (Linux) RollbackSharedLAN(_ context.Context, id string, _ struct{}) (network.SharedLANState, error) {
	return runSharedLANMutation("rollback", id)
}

func runSharedLANMutation(args ...string) (network.SharedLANState, error) {
	// The link can go down during activation and rollback. A closed HTTP
	// connection must leave the local change and its watchdog running.
	ctx, cancel := context.WithTimeout(context.Background(), sharedLANOperationTimeout)
	defer cancel()
	output, diagnostic, err := runLocalSystemService(ctx, defaultNodeUpdateTransactions, nil, 90*time.Second,
		&systemServiceSandbox{hostNetwork: true, resultLimit: 16 << 10},
		"/usr/lib/bbhyper/bbhyper-compute", append([]string{"network", "shared-lan"}, args...)...)
	if err != nil {
		if strings.Contains(diagnostic, network.ErrSharedLANPath.Error()) {
			return network.SharedLANState{}, VMError{Code: "shared_lan_path_unverified"}
		}
		if strings.Contains(diagnostic, network.ErrUplinkChanged.Error()) {
			return network.SharedLANState{}, VMError{Code: "uplink_changed"}
		}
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

func (c *Client) ConfirmSharedLAN(ctx context.Context, agentID, id string, panelPeer netip.Addr) (network.SharedLANState, error) {
	return c.finishSharedLAN(ctx, agentID, id, "confirm", "confirmed", sharedLANConfirm{PanelPeer: panelPeer})
}

func (c *Client) RollbackSharedLAN(ctx context.Context, agentID, id string) (network.SharedLANState, error) {
	return c.finishSharedLAN(ctx, agentID, id, "rollback", "rolled_back", struct{}{})
}

func (c *Client) finishSharedLAN(ctx context.Context, agentID, id, command, status string, input any) (network.SharedLANState, error) {
	result, err := c.getSharedLANState(ctx, agentID, id, command, input, true)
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
	request.Close = true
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
