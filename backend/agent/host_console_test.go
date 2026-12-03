package agent

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestHostConsoleBridge(t *testing.T) {
	const id = "40e1e2ca-4bfc-4ed8-9948-48406755809f"
	const token = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	terminal, service := net.Pipe()
	defer terminal.Close()
	defer service.Close()
	handler, err := Handler(token, id, nil, nil, nil, nil, nil, nil, nil, nil, NativeOperations{HostConsole: func(context.Context) (net.Conn, error) {
		return terminal, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	server, trust, cert := startTestAgent(t, handler)
	client, err := NewClient(server.URL, token, trust, cert)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	withoutCert, err := NewClient(server.URL, token, trust, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer withoutCert.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	if ws, err := withoutCert.OpenHostConsole(ctx, id); err == nil {
		_ = ws.CloseNow()
		t.Fatal("the bearer token bypassed client certificate authentication")
	}
	if ws, err := client.OpenHostConsole(ctx, "1710f370-d185-4d7e-84db-ec4565b14c62"); err == nil {
		_ = ws.CloseNow()
		t.Fatal("unexpected agent identity was accepted")
	} else {
		var failure *HTTPError
		if !errors.As(err, &failure) || failure.Status != http.StatusPreconditionFailed {
			t.Fatal(err)
		}
	}

	_ = service.SetDeadline(time.Now().Add(4 * time.Second))
	sentReady := make(chan error, 1)
	go func() {
		_, err := service.Write([]byte{hostConsoleReady})
		sentReady <- err
	}()
	ws, err := client.OpenHostConsole(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := <-sentReady; err != nil {
		t.Fatal(err)
	}
	input := append([]byte{hostConsoleInput}, []byte("typed")...)
	if err := ws.Write(ctx, websocket.MessageBinary, input); err != nil {
		t.Fatal(err)
	}
	frame := make([]byte, len(input)+2)
	if _, err := io.ReadFull(service, frame); err != nil || !bytes.Equal(frame, append([]byte{0, byte(len(input))}, input...)) {
		t.Fatalf("unexpected socket frame %v: %v", frame, err)
	}
	if _, err := io.WriteString(service, "terminal output"); err != nil {
		t.Fatal(err)
	}
	if kind, data, err := ws.Read(ctx); kind != websocket.MessageBinary || string(data) != "terminal output" || err != nil {
		t.Fatalf("unexpected terminal response %q: %v", data, err)
	}
	if err := ws.Write(ctx, websocket.MessageBinary, []byte{hostConsoleResize, 0, 0, 0, 24}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.Read(ctx); websocket.CloseStatus(err) != websocket.StatusUnsupportedData {
		t.Fatalf("invalid terminal dimensions did not close the connection: %v", err)
	}
	if _, err := service.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("disconnect did not close the private socket: %v", err)
	}
}
