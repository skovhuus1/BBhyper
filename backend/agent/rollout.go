package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"
	"virtualization-platform/compute-engine"
)

func nodeRolloutHandler(agentID string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !authorizeControlRequest(w, r, agentID, compute.ValidID) {
			return
		}
		var input compute.RolloutMove
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		d.DisallowUnknownFields()
		if r.Header.Get("Content-Type") != "application/json" || d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF || !input.Valid() || input.Operation != r.PathValue("id") || (input.Phase == "release" || input.Phase == "inspect") && agentID != input.Source || input.Phase == "stream" || input.Received || (input.Phase == "standby" || input.Phase == "activate" || input.Phase == "verify" || input.Phase == "prepare") && agentID != input.Target {
			writeVM(w, 400, VMError{"invalid_update_request"})
			return
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(65 * time.Second))
		data, _ := json.Marshal(input)
		ctx, stop := context.WithTimeout(r.Context(), 60*time.Second)
		defer stop()
		raw, _, err := runLocalSystemService(ctx, defaultNodeUpdateTransactions, data, 58*time.Second, &systemServiceSandbox{hostNetwork: true, stopOnCancel: true, privateTmp: true}, "/usr/lib/bbhyper/bbhyper-compute", "rollout-move")
		var result compute.RolloutMove
		if err != nil || len(raw) > 4096 || json.Unmarshal(raw, &result) != nil || !input.Matches(result) {
			writeVM(w, 409, VMError{"update_boot_rejected"})
			return
		}
		writeVM(w, 200, result)
	}
}

func (c *Client) ControlRolloutMove(ctx context.Context, id string, input compute.RolloutMove) (compute.RolloutMove, error) {
	var result compute.RolloutMove
	if !ValidID(id) || !input.Valid() {
		return result, ErrProtocol
	}
	req, err := c.operationRequest(ctx, id, "/v1/updates/"+input.Operation+"/move", input)
	if err != nil {
		return result, err
	}
	client := c.updateHTTPClient()
	defer client.CloseIdleConnections()
	response, err := serviceRequest(client, req)
	if err != nil {
		return result, err
	}
	defer response.Body.Close()
	if err = readUpdateResponse(response, &result); err != nil {
		return result, err
	}
	if !input.Matches(result) {
		return result, ErrProtocol
	}
	return result, nil
}
