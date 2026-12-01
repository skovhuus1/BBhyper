package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func applianceConsole(t *testing.T) (dial func(string, string, string) (*websocket.Conn, int, error), origin, support, readOnly string) {
	t.Helper()
	origin = os.Getenv("BBHYPER_CI_CONSOLE_ORIGIN")
	support = os.Getenv("BBHYPER_CI_SUPPORT_COOKIE")
	readOnly = os.Getenv("BBHYPER_CI_READONLY_COOKIE")
	if origin == "" || support == "" || readOnly == "" {
		t.Fatal("the appliance did not provide the console test users")
	}
	client := applianceHTTPClient(t, os.Getenv("BBHYPER_CI_CONSOLE_CERT"))
	dial = func(endpoint, requestOrigin, cookie string) (*websocket.Conn, int, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		ws, response, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{
			HTTPClient: client, HTTPHeader: http.Header{"Origin": {requestOrigin}, "Cookie": {cookie}},
		})
		if response != nil {
			return ws, response.StatusCode, err
		}
		return ws, 0, err
	}
	return dial, origin, support, readOnly
}

func applianceHTTPClient(t *testing.T, path string) *http.Client {
	t.Helper()
	cert, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	trust := x509.NewCertPool()
	if !trust.AppendCertsFromPEM(cert) {
		t.Fatal("could not load test appliance certificate")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: trust, MinVersion: tls.VersionTLS12}}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport}
}

func TestInstalledSerialConsole(t *testing.T) {
	endpoint := os.Getenv("BBHYPER_CI_CONSOLE_URL")
	if endpoint == "" {
		t.Skip("requires the installed BBHyper appliance")
	}
	dial, origin, support, readOnly := applianceConsole(t)
	for _, rejection := range []struct {
		origin string
		cookie string
		status int
	}{
		{"https://foreign.invalid", support, http.StatusForbidden},
		{origin, "", http.StatusUnauthorized},
		{origin, readOnly, http.StatusForbidden},
	} {
		ws, status, err := dial(endpoint, rejection.origin, rejection.cookie)
		if ws != nil {
			ws.CloseNow()
		}
		if err == nil || status != rejection.status {
			t.Fatalf("console handshake returned %d, want %d", status, rejection.status)
		}
	}

	connect := func() *websocket.Conn {
		t.Helper()
		ws, status, err := dial(endpoint, origin, support)
		if err != nil {
			t.Fatalf("support console returned %d: %v", status, err)
		}
		t.Cleanup(func() { _ = ws.CloseNow() })
		return ws
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	ready := func(ws *websocket.Conn) error {
		kind, data, err := ws.Read(ctx)
		if err == nil && (kind != websocket.MessageText || string(data) != "ready") {
			t.Fatal("expected readiness before guest output")
		}
		return err
	}
	first := connect()
	if err := ready(first); err != nil {
		t.Fatal(err)
	}
	second := connect()
	if err := ready(second); websocket.CloseStatus(err) != consoleBusy {
		t.Fatalf("concurrent console was not rejected: %v", err)
	}
	readConsoleMarker(t, ctx, first, "BBH!")
	if err := first.Write(ctx, websocket.MessageBinary, []byte("?")); err != nil {
		t.Fatal(err)
	}
	readConsoleMarker(t, ctx, first, "BBHYPER-SERIAL-INPUT-OK")
	_ = first.CloseNow()

	var reopened *websocket.Conn
	var reopenErr error
	for attempt := 0; attempt < 20; attempt++ {
		reopened = connect()
		reopenErr = ready(reopened)
		if reopenErr == nil {
			break
		}
		if websocket.CloseStatus(reopenErr) != consoleBusy {
			t.Fatal(reopenErr)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if reopenErr != nil {
		t.Fatalf("abrupt disconnect did not release the serial console: %v", reopenErr)
	}
	readConsoleMarker(t, ctx, reopened, "BBH!")
	if err := reopened.Close(websocket.StatusNormalClosure, ""); err != nil && !strings.Contains(err.Error(), "closed") {
		t.Fatal(err)
	}
}

func readConsoleMarker(t *testing.T, ctx context.Context, ws *websocket.Conn, marker string) {
	t.Helper()
	var tail []byte
	for {
		kind, data, err := ws.Read(ctx)
		if err != nil || kind != websocket.MessageBinary {
			t.Fatalf("no guest output for %q: %v\nLast serial output: %q", marker, err, tail)
		}
		tail = append(tail, data...)
		if bytes.Contains(tail, []byte(marker)) {
			return
		}
		if len(tail) > 2048 {
			tail = append(tail[:0], tail[len(tail)-2048:]...)
		}
	}
}
