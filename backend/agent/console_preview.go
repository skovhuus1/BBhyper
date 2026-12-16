package agent

import (
	"bytes"
	"context"
	"io"
	"mime"
	"net/http"

	"virtualization-platform/compute-engine"
)

func consolePreviewHandler(agentID string, capture func(context.Context, string) ([]byte, error)) http.HandlerFunc {
	slots := make(chan struct{}, 2)
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if len(r.Header.Values("Origin")) != 0 || r.Header.Get("X-BBHyper-Agent-ID") != agentID {
			http.Error(w, "A controller connection is required.", http.StatusForbidden)
			return
		}
		if !ValidID(id) {
			http.Error(w, "Invalid VM.", http.StatusBadRequest)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "Console previews are busy.", http.StatusTooManyRequests)
			return
		}
		frame, err := capture(r.Context(), id)
		if err != nil {
			http.Error(w, "The console preview is unavailable.", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(frame)
	}
}

func (c *Client) ConsolePreview(ctx context.Context, agentID, vmID string) ([]byte, error) {
	if !ValidID(agentID) || !ValidID(vmID) {
		return nil, VMError{"invalid_vm"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint+"/v1/vms/"+vmID+"/console-preview", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("X-BBHyper-Agent-ID", agentID)
	response, err := serviceRequest(c.client, req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, &HTTPError{Status: response.StatusCode}
	}
	kind, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || kind != "image/png" {
		return nil, ErrProtocol
	}
	frame, err := io.ReadAll(io.LimitReader(response.Body, compute.ConsoleFrameLimit+1))
	if err != nil {
		return nil, err
	}
	if len(frame) > compute.ConsoleFrameLimit || !bytes.HasPrefix(frame, []byte("\x89PNG\r\n\x1a\n")) {
		return nil, ErrProtocol
	}
	return frame, nil
}
