package agent

import (
	"context"
	"net/http"
	"time"

	"virtualization-platform/cluster-engine"
)

func quorumObservationHandler(agentID string, observe func(context.Context, string) cluster.QuorumObservation) http.HandlerFunc {
	slots := make(chan struct{}, 2)
	return func(w http.ResponseWriter, r *http.Request) {
		if !verifiedControllerTLS(r) {
			writeVM(w, http.StatusForbidden, VMError{"quorum_access_denied"})
			return
		}
		if r.PathValue("id") != agentID {
			writeVM(w, http.StatusNotFound, VMError{"quorum_host_mismatch"})
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			writeVM(w, http.StatusServiceUnavailable, VMError{"host_busy"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 7*time.Second)
		defer cancel()
		result := observe(ctx, agentID)
		if !result.Valid() {
			writeVM(w, http.StatusBadGateway, VMError{"quorum_status_invalid"})
			return
		}
		writeVM(w, http.StatusOK, result)
	}
}

func (c *Client) QuorumObservation(ctx context.Context, agentID string) (cluster.QuorumObservation, error) {
	var result cluster.QuorumObservation
	if !ValidID(agentID) {
		return result, ErrProtocol
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint+"/v1/quorum/"+agentID, nil)
	if err != nil {
		return result, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+c.token)
	if err := requestJSON(c.client, request, &result, 64<<10); err != nil {
		return cluster.QuorumObservation{}, err
	}
	if !result.Valid() {
		return cluster.QuorumObservation{}, ErrProtocol
	}
	return result, nil
}
