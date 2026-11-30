package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestInventoryRequiresVerifiedHostAndToken(t *testing.T) {
	const id = "40e1e2ca-4bfc-4ed8-9948-48406755809f"
	inventory := Snapshot{
		Protocol: ProtocolVersion, AgentID: id, Hostname: "bbhyper-test", Version: "0.1.0", Kernel: "6.12",
		Resources: []Resource{{Kind: "host", ExternalID: id, Name: "bbhyper-test", Node: "bbhyper-test", Status: "online"}},
	}
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{26}, 32))
	handler, err := Handler(token, func(context.Context) (Snapshot, error) { return inventory, nil })
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	trust := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	client, err := NewClient(server.URL, token, trust)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	observed, err := client.Inventory(t.Context())
	if err != nil || observed.AgentID != id || !slices.Equal(observed.Resources, inventory.Resources) {
		t.Fatalf("unexpected inventory %v, %v", observed, err)
	}

	wrongToken := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{57}, 32))
	client, err = NewClient(server.URL, wrongToken, trust)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_, err = client.Inventory(t.Context())
	var rejection *HTTPError
	if !errors.As(err, &rejection) || rejection.Status != http.StatusUnauthorized {
		t.Fatalf("unexpected authentication result: %v", err)
	}
	if _, err := NewClient(server.URL, token, ""); !errors.Is(err, ErrConfiguration) {
		t.Fatalf("expected rejection with missing trust, got %v", err)
	}
}

func TestLXCInventoryStates(t *testing.T) {
	rows, err := lxcInventory("NAME         STATE\napp          RUNNING\ndb server    FROZEN\ntest    STOPPED\n", "host")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0].Status != "running" || rows[1].Name != "db server" ||
		rows[1].Status != "suspended" || rows[2].Status != "stopped" {
		t.Fatalf("unexpected inventory %v", rows)
	}
}
