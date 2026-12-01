package agent

import (
	"context"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const ConsoleMessageLimit = 64 * 1024

func (c *Client) OpenSerialConsole(ctx context.Context, agentID, vmID string) (*websocket.Conn, error) {
	if !ValidID(agentID) || !ValidID(vmID) {
		return nil, VMError{"invalid_vm"}
	}
	// Scope the timeout to the handshake. The client timeout must not follow the upgraded stream.
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	client := &http.Client{Transport: c.client.Transport, CheckRedirect: c.client.CheckRedirect}
	ws, response, err := websocket.Dial(ctx, c.endpoint+"/v1/vms/"+vmID+"/serial-console", &websocket.DialOptions{
		HTTPClient: client,
		HTTPHeader: http.Header{
			"Authorization":      {"Bearer " + c.token},
			"X-BBHyper-Agent-Id": {agentID},
		},
	})
	if err != nil {
		if response != nil {
			return nil, &HTTPError{Status: response.StatusCode}
		}
		return nil, err
	}
	ws.SetReadLimit(ConsoleMessageLimit)
	return ws, nil
}

func serialHandler(agentID string, dial func(context.Context, string) (net.Conn, error)) http.HandlerFunc {
	var active sync.Map
	return func(w http.ResponseWriter, r *http.Request) {
		vmID := r.PathValue("id")
		switch {
		case len(r.Header.Values("Origin")) != 0:
			http.Error(w, "A controller connection is required.", http.StatusForbidden)
			return
		case r.Header.Get("X-BBHyper-Agent-ID") != agentID:
			http.Error(w, "Host identity mismatch.", http.StatusPreconditionFailed)
			return
		case !ValidID(vmID):
			http.Error(w, "Invalid VM.", http.StatusBadRequest)
			return
		}
		if _, loaded := active.LoadOrStore(vmID, struct{}{}); loaded {
			http.Error(w, "The serial console is already in use.", http.StatusConflict)
			return
		}
		defer active.Delete(vmID)
		dialContext, stopDial := context.WithTimeout(r.Context(), 3*time.Second)
		serial, err := dial(dialContext, vmID)
		stopDial()
		if err != nil {
			http.Error(w, "The VM serial console is unavailable.", http.StatusServiceUnavailable)
			return
		}
		defer serial.Close()
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		// Once upgraded, loss of either endpoint ends the session and releases the VM slot.
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		stream := websocket.NetConn(ctx, ws, websocket.MessageBinary)
		ws.SetReadLimit(ConsoleMessageLimit)
		defer stream.Close()
		done := make(chan struct{})
		go func() {
			defer close(done)
			buffer := make([]byte, 8192)
			for {
				size, err := serial.Read(buffer)
				if size > 0 {
					_ = stream.SetWriteDeadline(time.Now().Add(5 * time.Second))
					if _, err := stream.Write(buffer[:size]); err != nil {
						return
					}
				}
				if err != nil {
					return
				}
			}
		}()
		input := make(chan struct{})
		go func() {
			defer close(input)
			buffer := make([]byte, 8192)
			for {
				size, err := stream.Read(buffer)
				if size > 0 {
					_ = serial.SetWriteDeadline(time.Now().Add(5 * time.Second))
					if _, err := serial.Write(buffer[:size]); err != nil {
						return
					}
				}
				if err != nil {
					return
				}
			}
		}()
		select {
		case <-input:
		case <-done:
		}
		_ = serial.Close()
		cancel()
		<-input
		<-done
	}
}
