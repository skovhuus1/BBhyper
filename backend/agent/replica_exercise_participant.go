package agent

import (
	"context"
	"net"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"virtualization-platform/backup-engine"
)

const replicaExerciseParticipantPath = "/v1/replica-exercise-participants/"

func (c *Client) OpenReplicaExerciseParticipant(ctx context.Context, agentID, id string) (net.Conn, error) {
	if !ValidID(agentID) || !ValidID(id) {
		return nil, ErrProtocol
	}
	ws, err := c.dialAgentWebSocket(ctx, agentID, replicaExerciseParticipantPath+id)
	if err != nil {
		return nil, err
	}
	stream := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	ws.SetReadLimit(backup.ExerciseMessageLimit + 7)
	return stream, nil
}

func replicaExerciseParticipantHandler(agentID string, dial func(context.Context, string) (net.Conn, error)) http.HandlerFunc {
	active := make(chan struct{}, 1)
	return func(w http.ResponseWriter, r *http.Request) {
		identity := r.Header.Values("X-BBHyper-Agent-ID")
		id := r.PathValue("id")
		switch {
		case !verifiedControllerTLS(r) || len(r.Header.Values("Origin")) != 0:
			http.Error(w, "A controller connection is required.", http.StatusForbidden)
			return
		case len(identity) != 1 || identity[0] != agentID:
			http.Error(w, "Host identity mismatch.", http.StatusPreconditionFailed)
			return
		case !ValidID(id) || r.URL.ForceQuery || r.URL.RawQuery != "" || r.URL.EscapedPath() != r.URL.Path:
			http.Error(w, "Invalid replica exercise.", http.StatusBadRequest)
			return
		}
		select {
		case active <- struct{}{}:
			defer func() { <-active }()
		default:
			http.Error(w, "A replica exercise participant is already in use.", http.StatusConflict)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ctx, cancel := context.WithTimeout(context.Background(), backup.ExerciseLifetime+15*time.Second)
		defer cancel()
		start, stopStart := context.WithTimeout(ctx, 10*time.Second)
		worker, err := dial(start, id)
		stopStart()
		if err != nil {
			_ = ws.Close(websocket.StatusTryAgainLater, "The exercise worker is unavailable.")
			return
		}
		defer worker.Close()
		remote := websocket.NetConn(ctx, ws, websocket.MessageBinary)
		ws.SetReadLimit(backup.ExerciseMessageLimit + 7)
		forwardExerciseStream(cancel, ws, remote, worker)
	}
}

func forwardExerciseStream(cancel context.CancelFunc, ws *websocket.Conn, remote, worker net.Conn) {
	done := make(chan struct{}, 2)
	copyStream := func(to, from net.Conn) {
		defer func() { done <- struct{}{} }()
		var buffer [32 * 1024]byte
		for {
			n, err := from.Read(buffer[:])
			if n > 0 {
				_ = to.SetWriteDeadline(time.Now().Add(5 * time.Second))
				written, writeErr := to.Write(buffer[:n])
				if writeErr != nil || written != n {
					return
				}
			}
			if err != nil || n == 0 {
				return
			}
		}
	}
	go copyStream(remote, worker)
	go copyStream(worker, remote)
	<-done
	cancel()
	_ = ws.CloseNow()
	_ = worker.Close()
	<-done
}
