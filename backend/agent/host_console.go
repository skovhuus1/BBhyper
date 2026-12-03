package agent

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/coder/websocket"
)

const (
	hostConsoleReady    = 1
	hostConsoleInput    = 0
	hostConsoleResize   = 1
	hostConsoleMaxInput = 16 * 1024
)

type HostConsoleDial func(context.Context) (net.Conn, error)

func (c *Client) OpenHostConsole(ctx context.Context, agentID string) (*websocket.Conn, error) {
	if !ValidID(agentID) {
		return nil, VMError{"invalid_host"}
	}
	return c.dialConsole(ctx, agentID, "/v1/host-console")
}

func hostConsoleHandler(agentID string, dial HostConsoleDial) http.HandlerFunc {
	slots := make(chan struct{}, 4)
	return func(w http.ResponseWriter, r *http.Request) {
		identity := r.Header.Values("X-BBHyper-Agent-ID")
		switch {
		case !verifiedControllerTLS(r) || len(r.Header.Values("Origin")) != 0:
			http.Error(w, "A controller connection is required.", http.StatusForbidden)
			return
		case len(identity) != 1 || identity[0] != agentID:
			http.Error(w, "Host identity mismatch.", http.StatusPreconditionFailed)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "All host console sessions are in use.", http.StatusConflict)
			return
		}

		start, stop := context.WithTimeout(r.Context(), 5*time.Second)
		terminal, err := dial(start)
		if err == nil {
			if deadline, ok := start.Deadline(); ok {
				_ = terminal.SetReadDeadline(deadline)
			}
			var ready [1]byte
			if _, err = io.ReadFull(terminal, ready[:]); err == nil && ready[0] != hostConsoleReady {
				err = ErrProtocol
			}
			_ = terminal.SetReadDeadline(time.Time{})
		}
		stop()
		if terminal != nil {
			defer terminal.Close()
		}
		if err != nil {
			http.Error(w, "The host console is unavailable.", http.StatusServiceUnavailable)
			return
		}

		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ws.SetReadLimit(hostConsoleMaxInput + 1)
		relayHostTerminal(context.Background(), ws, terminal)
	}
}

func relayHostTerminal(ctx context.Context, ws *websocket.Conn, terminal net.Conn) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 2)
	go func() {
		var buffer [hostConsoleMaxInput]byte
		for {
			n, err := terminal.Read(buffer[:])
			if n > 0 {
				write, stop := context.WithTimeout(ctx, 5*time.Second)
				writeErr := ws.Write(write, websocket.MessageBinary, buffer[:n])
				stop()
				if writeErr != nil {
					done <- writeErr
					return
				}
			}
			if err != nil {
				done <- err
				return
			}
		}
	}()
	go func() {
		done <- copyHostConsoleInput(ctx, ws, terminal)
	}()
	err := <-done
	_ = terminal.Close()
	if errors.Is(err, ErrProtocol) {
		_ = ws.Close(websocket.StatusUnsupportedData, "Invalid terminal data")
	}
	cancel()
	_ = ws.CloseNow()
	<-done
}

func copyHostConsoleInput(ctx context.Context, ws *websocket.Conn, terminal net.Conn) error {
	for {
		kind, data, err := ws.Read(ctx)
		if err != nil {
			return err
		}
		if kind != websocket.MessageBinary || !validHostConsoleFrame(data) {
			return ErrProtocol
		}
		frame := binary.BigEndian.AppendUint16(make([]byte, 0, len(data)+2), uint16(len(data)))
		frame = append(frame, data...)
		_ = terminal.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err := terminal.Write(frame); err != nil {
			return err
		}
	}
}

func validHostConsoleFrame(data []byte) bool {
	if len(data) < 2 || len(data) > hostConsoleMaxInput+1 {
		return false
	}
	switch data[0] {
	case hostConsoleInput:
		return true
	case hostConsoleResize:
		if len(data) != 5 {
			return false
		}
		columns := binary.BigEndian.Uint16(data[1:3])
		rows := binary.BigEndian.Uint16(data[3:5])
		return columns > 0 && columns <= 1000 && rows > 0 && rows <= 500
	default:
		return false
	}
}
