package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"

	"virtualization-platform/update-engine"
)

type UpdatePlanRequest struct {
	Channel      string `json:"channel"`
	ExpectedPlan string `json:"expectedPlan,omitempty"`
}

func (input UpdatePlanRequest) valid() bool {
	return update.ValidChannel(input.Channel) && (input.ExpectedPlan == "" || update.ValidID(input.ExpectedPlan))
}

func nodeUpdatePlanHandler(agentID string, receiver *UpdateReceiver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !authorizeNodeUpdate(w, r, agentID) {
			return
		}
		contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || contentType != "application/json" {
			writeVM(w, http.StatusBadRequest, VMError{"invalid_update_request"})
			return
		}
		body := http.MaxBytesReader(w, r.Body, 4096)
		defer body.Close()
		decoder := json.NewDecoder(body)
		decoder.DisallowUnknownFields()
		var input UpdatePlanRequest
		if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF || !input.valid() {
			writeVM(w, http.StatusBadRequest, VMError{"invalid_update_request"})
			return
		}
		if input.Channel != receiver.policy.Channel {
			writeVM(w, http.StatusConflict, VMError{"update_plan_rejected"})
			return
		}
		select {
		case receiver.slot <- struct{}{}:
			defer func() { <-receiver.slot }()
		default:
			writeVM(w, http.StatusServiceUnavailable, VMError{"host_busy"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), UpdateDeliveryTimeout)
		defer cancel()
		deadline, _ := ctx.Deadline()
		if err := http.NewResponseController(w).SetWriteDeadline(deadline); err != nil {
			writeVM(w, http.StatusServiceUnavailable, VMError{"update_plan_interrupted"})
			return
		}
		result, err := update.PlanCachedNode(ctx, receiver.cache, r.PathValue("id"), receiver.policy.Channel,
			receiver.paths.SystemRoot, receiver.paths.Transactions, input.ExpectedPlan, receiver.keys)
		switch {
		case err == nil:
			writeVM(w, http.StatusOK, result)
		case errors.Is(err, update.ErrDeliveryMissing):
			writeVM(w, http.StatusNotFound, VMError{"update_node_cache_missing"})
		case errors.Is(err, update.ErrNodePlanChanged):
			writeVM(w, http.StatusConflict, VMError{"update_plan_changed"})
		case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
			writeVM(w, http.StatusServiceUnavailable, VMError{"update_plan_interrupted"})
		default:
			writeVM(w, http.StatusUnprocessableEntity, VMError{"update_plan_rejected"})
		}
	}
}

func (c *Client) PlanUpdate(ctx context.Context, agentID, manifestID string, input UpdatePlanRequest) (update.NodePreview, error) {
	if !ValidID(agentID) || !update.ValidID(manifestID) || !input.valid() {
		return update.NodePreview{}, VMError{"invalid_update_request"}
	}
	ctx, cancel := context.WithTimeout(ctx, UpdateDeliveryTimeout)
	defer cancel()
	request, err := c.operationRequest(ctx, agentID, "/v1/updates/"+manifestID+"/plan", input)
	if err != nil {
		return update.NodePreview{}, err
	}
	stream := c.updateHTTPClient()
	defer stream.CloseIdleConnections()
	response, err := serviceRequest(stream, request)
	if err != nil {
		return update.NodePreview{}, err
	}
	defer response.Body.Close()
	var plan update.NodePreview
	if err := readUpdateResponse(response, &plan); err != nil {
		return update.NodePreview{}, err
	}
	if !plan.Valid(manifestID, input.Channel, input.ExpectedPlan) {
		return update.NodePreview{}, ErrProtocol
	}
	return plan, nil
}
