package agent

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"time"

	"virtualization-platform/compute-engine"
)

type ManagementGatewayCommand struct {
	Action   string     `json:"action"`
	ID       string     `json:"id"`
	Gateway  netip.Addr `json:"gateway,omitzero"`
	Revision string     `json:"revision,omitempty"`
}

func (request ManagementGatewayCommand) Valid() bool {
	if !ValidID(request.ID) {
		return false
	}
	switch request.Action {
	case "status", "confirm", "rollback":
		return !request.Gateway.IsValid() && request.Revision == ""
	case "preview":
		return request.Gateway.Is4() && request.Revision == ""
	case "apply":
		return request.Gateway.Is4() && compute.ValidMediaDigest(request.Revision)
	}
	return false
}

type ManagementGatewayRoute struct {
	Device  string     `json:"device"`
	Gateway netip.Addr `json:"gateway"`
}

type ManagementGatewayInterface struct {
	Address netip.Prefix `json:"address"`
}

type ManagementGatewayState struct {
	Status           string                      `json:"status"`
	ID               string                      `json:"id,omitempty"`
	Before           *ManagementGatewayRoute     `json:"before,omitempty"`
	After            *ManagementGatewayRoute     `json:"after,omitempty"`
	Interface        *ManagementGatewayInterface `json:"interface,omitempty"`
	Revision         string                      `json:"revision,omitempty"`
	Origin           string                      `json:"origin,omitempty"`
	Reason           string                      `json:"reason,omitempty"`
	SecondsRemaining int                         `json:"secondsRemaining,omitempty"`
	LocalOnly        bool                        `json:"localOnly"`
}

func (state ManagementGatewayState) validFor(request ManagementGatewayCommand) bool {
	if state.SecondsRemaining < 0 || state.SecondsRemaining > 90 {
		return false
	}
	switch state.Status {
	case "idle":
		return request.Action == "status" && state.ID == "" &&
			(state.Reason == "unsupported" || state.hasRoute())
	case "preview":
		return request.Action == "preview" && state.ID == request.ID && state.hasRoute() &&
			state.After != nil && state.After.Gateway == request.Gateway && compute.ValidMediaDigest(state.Revision)
	case "pending", "confirmed", "rolled_back", "needs_review":
		if !ValidID(state.ID) || !state.hasRoute() || state.After == nil || !state.After.Gateway.Is4() ||
			state.After.Device != state.Before.Device || !compute.ValidMediaDigest(state.Revision) {
			return false
		}
		if request.Action == "status" {
			return true
		}
		if state.ID != request.ID || state.Origin != "controller" {
			return false
		}
		switch request.Action {
		case "apply":
			return state.Revision == request.Revision && state.After.Gateway == request.Gateway
		case "confirm":
			return state.Status == "confirmed"
		case "rollback":
			return state.Status == "rolled_back" || state.Status == "needs_review"
		}
	}
	return false
}

func (state ManagementGatewayState) hasRoute() bool {
	return state.Before != nil && state.Before.Device != "" && state.Before.Gateway.Is4() &&
		state.Interface != nil && state.Interface.Address.IsValid() && state.Interface.Address.Addr().Is4()
}

type ManagementGatewayControl func(context.Context, string, ManagementGatewayCommand) (ManagementGatewayState, error)

func ControlManagementGateway(ctx context.Context, _ string, request ManagementGatewayCommand) (ManagementGatewayState, error) {
	deadline := time.Now().Add(25 * time.Second)
	if earlier, ok := ctx.Deadline(); ok && earlier.Before(deadline) {
		deadline = earlier
	}
	dialer := net.Dialer{Deadline: deadline}
	conn, err := dialer.DialContext(ctx, "unix", "/run/bbh-management-gateway.sock")
	if err != nil {
		return ManagementGatewayState{}, VMError{"management_gateway_unsupported"}
	}
	defer conn.Close()
	if err := conn.SetDeadline(deadline); err != nil {
		return ManagementGatewayState{}, err
	}
	if err := json.NewEncoder(conn).Encode(request); err != nil {
		return ManagementGatewayState{}, err
	}
	var response struct {
		Result *ManagementGatewayState `json:"result"`
		Error  string                  `json:"error"`
	}
	decoder := json.NewDecoder(io.LimitReader(conn, 4097))
	if err := decoder.Decode(&response); err != nil || decoder.Decode(new(any)) != io.EOF {
		return ManagementGatewayState{}, ErrProtocol
	}
	if response.Result == nil {
		switch response.Error {
		case "host_busy", "host_unavailable", "management_gateway_unsupported", "management_gateway_changed", "management_gateway_unconfirmed":
			return ManagementGatewayState{}, VMError{response.Error}
		}
	} else if response.Error == "" && response.Result.validFor(request) {
		return *response.Result, nil
	}
	return ManagementGatewayState{}, ErrProtocol
}

func managementGatewayHandler(agentID string, control ManagementGatewayControl) http.HandlerFunc {
	slots := make(chan struct{}, 1)
	return func(w http.ResponseWriter, r *http.Request) {
		if !verifiedControllerTLS(r) {
			writeVM(w, http.StatusForbidden, VMError{"management_gateway_mtls_required"})
			return
		}
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		peer, parseErr := netip.ParseAddr(host)
		localOnly := err != nil || parseErr != nil || peer.Unmap().IsLoopback()
		handler := boundedOperationHandler(agentID, slots, "invalid_management_gateway",
			func(ctx context.Context, id string, input ManagementGatewayCommand) (ManagementGatewayState, error) {
				if localOnly && input.Action != "status" {
					return ManagementGatewayState{}, VMError{"management_gateway_local_only"}
				}
				state, err := control(ctx, id, input)
				state.LocalOnly = localOnly
				return state, err
			}, func(id string, input ManagementGatewayCommand) bool { return id == input.ID && input.Valid() },
			28*time.Second, 1024)
		handler(w, r)
	}
}

func (c *Client) ManagementGateway(ctx context.Context, agentID string, input ManagementGatewayCommand) (ManagementGatewayState, error) {
	var state ManagementGatewayState
	if !ValidID(agentID) || !input.Valid() {
		return state, ErrProtocol
	}
	request, err := c.operationRequest(ctx, agentID, "/v1/management-gateway/"+input.ID, input)
	if err != nil {
		return state, err
	}
	request.Close = true
	client := c.longClient(28 * time.Second)
	defer client.CloseIdleConnections()
	if err := requestJSON(client, request, &state, 4096); err != nil {
		return ManagementGatewayState{}, err
	}
	if !state.validFor(input) {
		return ManagementGatewayState{}, ErrProtocol
	}
	return state, nil
}
