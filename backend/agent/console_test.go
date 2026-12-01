package agent

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestSerialConsoleBridge(t *testing.T) {
	const id = "40e1e2ca-4bfc-4ed8-9948-48406755809f"
	const token = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	guest, serial := net.Pipe()
	defer guest.Close()
	defer serial.Close()
	handler, err := Handler(token, id, nil, nil, nil, nil, nil, nil, nil,
		func(_ context.Context, vmID string, kind ConsoleKind) (net.Conn, error) {
			if vmID != id || kind != SerialConsole {
				t.Error("serial dial received the wrong VM identity")
			}
			return serial, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	checkRejection := func(client *Client, agentID string, expected int) {
		t.Helper()
		ws, err := client.OpenConsole(ctx, agentID, id, SerialConsole)
		if ws != nil {
			ws.CloseNow()
		}
		var failure *HTTPError
		if !errors.As(err, &failure) || failure.Status != expected {
			t.Fatalf("serial console should return HTTP %d: %v", expected, err)
		}
	}
	client := &Client{endpoint: server.URL, client: server.Client()}
	checkRejection(client, id, http.StatusUnauthorized)
	client.token = token
	checkRejection(client, "1710f370-d185-4d7e-84db-ec4565b14c62", http.StatusPreconditionFailed)
	ws, err := client.OpenConsole(ctx, id, id, SerialConsole)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	checkRejection(client, id, http.StatusConflict)
	_ = guest.SetDeadline(time.Now().Add(4 * time.Second))
	if err := ws.Write(ctx, websocket.MessageBinary, []byte("input\r")); err != nil {
		t.Fatal(err)
	}
	typed := make([]byte, len("input\r"))
	if _, err := io.ReadFull(guest, typed); err != nil || string(typed) != "input\r" {
		t.Fatalf("guest did not receive console input: %v", err)
	}
	if _, err := io.WriteString(guest, "guest output"); err != nil {
		t.Fatal(err)
	}
	kind, data, err := ws.Read(ctx)
	if err != nil || kind != websocket.MessageBinary || string(data) != "guest output" {
		t.Fatalf("controller did not receive guest output: %v", err)
	}
	_ = ws.CloseNow()
	if _, err := guest.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("closing controller did not close the guest serial connection: %v", err)
	}
}
