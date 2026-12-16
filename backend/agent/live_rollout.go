package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"virtualization-platform/compute-engine"
)

const moveHeader = "X-BBHyper-Rollout"

func liveRolloutHandler(agentID string, transfer func(context.Context, compute.RolloutMove, io.Reader, io.Writer) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !authorizeControlRequest(w, r, agentID, compute.ValidID) {
			return
		}
		var input compute.RolloutMove
		raw, err := base64.RawURLEncoding.DecodeString(r.Header.Get(moveHeader))
		if err != nil || len(raw) > 4096 || json.Unmarshal(raw, &input) != nil || !input.Valid() || input.Phase != "stream" || input.Operation != r.PathValue("id") || agentID != input.Source && agentID != input.Target {
			writeVM(w, 400, VMError{"invalid_update_request"})
			return
		}
		deadline := time.Now().Add(8 * time.Minute)
		ctl := http.NewResponseController(w)
		ctx, stop := context.WithDeadline(r.Context(), deadline)
		defer stop()
		if ctl.SetWriteDeadline(deadline) != nil || ctl.SetReadDeadline(deadline) != nil {
			writeVM(w, 503, VMError{"update_boot_interrupted"})
			return
		}
		if agentID == input.Source {
			if r.ContentLength != 0 {
				writeVM(w, 400, VMError{"invalid_update_request"})
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Trailer", "X-BBHyper-Complete")
			w.WriteHeader(200)
			if ctl.Flush() != nil {
				return
			}
			if transfer(ctx, input, nil, w) == nil {
				w.Header().Set("X-BBHyper-Complete", "yes")
			}
			return
		}
		if r.Header.Get("Content-Type") != "application/octet-stream" || transfer(ctx, input, r.Body, nil) != nil {
			writeVM(w, 409, VMError{"update_boot_interrupted"})
			return
		}
		writeVM(w, 200, input)
	}
}

// Relay directly between two pinned mTLS sessions without buffering guest RAM
// in the database, on disk or in a job result.
func (c *Client) RelayRollout(ctx context.Context, target *Client, input compute.RolloutMove) error {
	if !input.Valid() || input.Phase != "stream" {
		return fmt.Errorf("invalid migration command: %w", ErrProtocol)
	}
	data, _ := json.Marshal(input)
	open := func(client *Client, id string, body io.Reader) (*http.Response, error) {
		request, err := http.NewRequestWithContext(ctx, http.MethodPut, client.endpoint+"/v1/updates/"+input.Operation+"/stream", body)
		if err != nil {
			return nil, err
		}
		request.Header.Set("Authorization", "Bearer "+client.token)
		request.Header.Set("X-BBHyper-Agent-ID", id)
		request.Header.Set(moveHeader, base64.RawURLEncoding.EncodeToString(data))
		request.Header.Set("Content-Type", "application/octet-stream")
		request.Header.Set("Accept-Encoding", "identity")
		stream := client.updateHTTPClient()
		defer stream.CloseIdleConnections()
		return serviceRequest(stream, request)
	}
	source, err := open(c, input.Source, nil)
	if err != nil {
		return err
	}
	defer source.Body.Close()
	if source.StatusCode != 200 || source.Header.Get("Content-Type") != "application/octet-stream" {
		return fmt.Errorf("migration source HTTP %d: %w", source.StatusCode, ErrProtocol)
	}
	destination, err := open(target, input.Target, source.Body)
	if err != nil {
		return err
	}
	defer destination.Body.Close()
	var receipt compute.RolloutMove
	if err = readUpdateResponse(destination, &receipt); err != nil {
		return err
	}
	if receipt != input || source.Trailer.Get("X-BBHyper-Complete") != "yes" {
		return fmt.Errorf("invalid migration receipt (matched=%t,confirmed=%t): %w", receipt == input, source.Trailer.Get("X-BBHyper-Complete") == "yes", ErrProtocol)
	}
	return nil
}
