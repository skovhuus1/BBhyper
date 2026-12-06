package agent

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"virtualization-platform/compute-engine"
)

func TestManagementGatewayRequiresRemoteControllerForChanges(t *testing.T) {
	node, operation := compute.NewID(), compute.NewID()
	var calls int
	mux := http.NewServeMux()
	mux.Handle("PUT /v1/management-gateway/{id}", managementGatewayHandler(node,
		func(_ context.Context, id string, input ManagementGatewayCommand) (ManagementGatewayState, error) {
			calls++
			if id != operation || input.ID != operation {
				t.Fatal("the gateway operation targeted a different transaction")
			}
			return ManagementGatewayState{ID: id, Status: "confirmed", Origin: "controller",
				Before:    &ManagementGatewayRoute{Device: "eth0", Gateway: netip.MustParseAddr("192.0.2.1")},
				After:     &ManagementGatewayRoute{Device: "eth0", Gateway: netip.MustParseAddr("192.0.2.3")},
				Interface: &ManagementGatewayInterface{Address: netip.MustParsePrefix("192.0.2.2/24")},
				Revision:  strings.Repeat("a", 64)}, nil
		}))
	request := func(action, peer, agentID string, authenticated bool) *httptest.ResponseRecorder {
		t.Helper()
		data, err := json.Marshal(ManagementGatewayCommand{Action: action, ID: operation})
		if err != nil {
			t.Fatal(err)
		}
		httpRequest := httptest.NewRequest(http.MethodPut, "/v1/management-gateway/"+operation, bytes.NewReader(data))
		httpRequest.Header.Set("Content-Type", "application/json")
		httpRequest.Header.Set("X-BBHyper-Agent-ID", agentID)
		httpRequest.RemoteAddr = peer
		if authenticated {
			httpRequest.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{{}}}}
		}
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, httpRequest)
		return recorder
	}
	if got := request("confirm", "192.0.2.10:1111", node, false); got.Code != http.StatusForbidden {
		t.Fatalf("unverified controller received status %d", got.Code)
	}
	if got := request("confirm", "192.0.2.10:1111", compute.NewID(), true); got.Code != http.StatusConflict ||
		!strings.Contains(got.Body.String(), "host_identity") {
		t.Fatalf("unrelated agent received status %d: %s", got.Code, got.Body)
	}
	if got := request("confirm", "[::ffff:127.0.0.1]:1111", node, true); got.Code != http.StatusConflict ||
		!strings.Contains(got.Body.String(), "management_gateway_local_only") {
		t.Fatalf("loopback controller could confirm a route: %d %s", got.Code, got.Body)
	}
	if calls != 0 {
		t.Fatal("a rejected request reached the privileged helper")
	}
	if got := request("confirm", "192.0.2.10:1111", node, true); got.Code != http.StatusOK ||
		!strings.Contains(got.Body.String(), "confirmed") {
		t.Fatalf("verified remote controller could not confirm a gateway: %d %s", got.Code, got.Body)
	}
}
