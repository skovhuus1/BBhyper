package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestInstalledHostConsole(t *testing.T) {
	endpoint := os.Getenv("BBHYPER_CI_HOST_CONSOLE_URL")
	if endpoint == "" {
		t.Skip("requires the installed BBHyper appliance")
	}
	dial, origin, support, readOnly := applianceConsole(t)
	admin := os.Getenv("BBHYPER_CI_HOST_CONSOLE_COOKIE")
	if admin == "" {
		t.Fatal("missing host console administrator session")
	}
	for _, rejection := range []struct {
		origin string
		cookie string
		status int
	}{
		{"https://foreign.invalid", admin, http.StatusForbidden},
		{origin, "", http.StatusUnauthorized},
		{origin, readOnly, http.StatusForbidden},
		{origin, support, http.StatusForbidden},
	} {
		ws, status, err := dial(endpoint, rejection.origin, rejection.cookie)
		if ws != nil {
			_ = ws.CloseNow()
		}
		if err == nil || status != rejection.status {
			t.Fatalf("host console handshake returned %d, want %d: %v", status, rejection.status, err)
		}
	}
	ws, status, err := dial(endpoint, origin, admin)
	if err != nil {
		t.Fatalf("host console returned %d: %v", status, err)
	}
	defer ws.CloseNow()
	ctx, cancel := context.WithTimeout(t.Context(), 32*time.Second)
	defer cancel()
	if kind, data, err := ws.Read(ctx); err != nil || kind != websocket.MessageText || string(data) != "ready" {
		t.Fatalf("host console did not become ready: %v", err)
	}
	if err := ws.Write(ctx, websocket.MessageBinary, []byte{1, 0, 113, 0, 37}); err != nil {
		t.Fatal(err)
	}
	input := "printf 'BBHYPER_HOST_%s|%s|%s\\n' \"$(id -un)\" \"$(hostname)\" \"$(stty size)\"\n"
	if err := ws.Write(ctx, websocket.MessageBinary, append([]byte{0}, []byte(input)...)); err != nil {
		t.Fatal(err)
	}
	hostname, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	readConsoleMarker(t, ctx, ws, "BBHYPER_HOST_root|"+hostname+"|37 113")
	revokeConsoleSession(t, ctx, origin, admin)

	for {
		_, _, err := ws.Read(ctx)
		if err == nil {
			continue
		}
		if websocket.CloseStatus(err) != consoleDenied {
			t.Fatalf("logging out did not revoke the running root console: %v", err)
		}
		break
	}
}

func revokeConsoleSession(t *testing.T, ctx context.Context, origin, cookie string) {
	t.Helper()
	client := applianceHTTPClient(t, os.Getenv("BBHYPER_CI_CONSOLE_CERT"))
	request := func(method, path, csrf string) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, origin+"/api/v1/"+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Cookie", cookie)
		req.Header.Set("Origin", origin)
		if csrf != "" {
			req.Header.Set("X-CSRF-Token", csrf)
		}
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	session := request(http.MethodGet, "session", "")
	defer session.Body.Close()
	fields := map[string]json.RawMessage{}
	var token string
	if session.StatusCode != http.StatusOK || json.NewDecoder(session.Body).Decode(&fields) != nil ||
		json.Unmarshal(fields["csrfToken"], &token) != nil || token == "" {
		t.Fatal("could not load CSRF token for test session")
	}
	logout := request(http.MethodPost, "logout", token)
	defer logout.Body.Close()
	if logout.StatusCode != http.StatusNoContent {
		t.Fatalf("logout returned %d", logout.StatusCode)
	}
}
