package agent

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestServiceNetworks(t *testing.T) {
	mode := os.Getenv("BBH_TEST_NETWORK_ROLE")
	host := "example.com:9443"
	payload := strings.Repeat("payload", 1024)
	if mode == "listen" {
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// A routed request uses Connection: close. Responding before the
			// final TLS records arrive can reset the socket during the POST.
			body, err := io.ReadAll(io.LimitReader(r.Body, int64(len(payload)+1)))
			if err != nil || r.Method != http.MethodPost || string(body) != payload {
				http.Error(w, "incomplete service request", http.StatusBadRequest)
				return
			}
			if r.Host != host || r.TLS.ServerName != "example.com" {
				w.WriteHeader(403)
				return
			}
			local := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
			fmt.Fprint(w, local.String())
		}))
		server.Listener.Close()
		var err error
		server.Listener, err = net.Listen("tcp4", "0.0.0.0:9443")
		if err != nil {
			t.Fatal(err)
		}
		server.StartTLS()
		defer server.Close()
		if err = os.WriteFile(os.Getenv("BBH_TEST_CA"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(90 * time.Second)
		return
	}
	profiles := map[string]map[string]string{host: {}}
	paths := []string{"/v1/inventory", "/v1/replica-peer/disk", "/v1/updates/uuid/stream", "/v1/backup-creations/uuid"}
	for i, path := range paths {
		role := serviceNetwork(path)
		profiles[host][role] = fmt.Sprintf("10.%d.0.2:9443", i+1)
	}
	if len(profiles[host]) != 4 {
		t.Fatal("mixed service classes")
	}
	if mode != "probe" {
		return
	}
	data, _ := json.Marshal(profiles)
	t.Setenv("BBHYPER_SERVICE_NETWORKS", string(data))
	cert, err := os.ReadFile(os.Getenv("BBH_TEST_CA"))
	if err != nil {
		t.Fatal(err)
	}
	client, err := NewClient("https://"+host, strings.Repeat("A", 43), string(cert), nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, path := range paths {
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		req, _ := http.NewRequestWithContext(ctx, "POST", "https://"+host+path, strings.NewReader(payload))
		resp, e := serviceRequest(client.client, req)
		if e != nil {
			cancel()
			t.Fatal(e)
		}
		body, e := io.ReadAll(resp.Body)
		resp.Body.Close()
		cancel()
		if e != nil || string(body) != fmt.Sprintf("10.%d.0.2:9443", i+1) {
			t.Fatalf("route %s %s %v", path, body, e)
		}
		t.Log(path, string(body))
	}
}
