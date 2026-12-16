package agent

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
)

func serviceNetwork(path string) string {
	switch {
	case strings.HasPrefix(path, "/v1/updates/") && (strings.HasSuffix(path, "/move") || strings.HasSuffix(path, "/stream")):
		return "migration"
	case strings.HasPrefix(path, "/v1/backup-") || strings.HasPrefix(path, "/v1/recovery-files"):
		return "backup"
	}
	for _, prefix := range []string{"storage", "replica-", "local-replications", "filesystem-", "disk-imports", "vm-storage-"} {
		if strings.HasPrefix(path, "/v1/"+prefix) {
			return "storage"
		}
	}
	return "management"
}

// Override only the TCP destination. Preserve SNI, HTTP Host, authentication
// and trust. Never retry protected traffic on the management connection.
func serviceRequest(client *http.Client, req *http.Request) (*http.Response, error) {
	raw := os.Getenv("BBHYPER_SERVICE_NETWORKS")
	if raw == "" {
		return client.Do(req)
	}
	var profiles map[string]map[string]string
	if json.Unmarshal([]byte(raw), &profiles) != nil || profiles == nil {
		return nil, ErrConfiguration
	}
	routes, ok := profiles[req.URL.Host]
	if !ok {
		return client.Do(req)
	}
	address, err := netip.ParseAddrPort(routes[serviceNetwork(req.URL.Path)])
	if err != nil || address.Port() == 0 || address.Addr().IsUnspecified() || address.Addr().IsMulticast() {
		return nil, ErrConfiguration
	}
	routed := *client
	var tr *http.Transport
	switch t := client.Transport.(type) {
	case *http.Transport:
		tr = t.Clone()
		routed.Transport = tr
	case isoPeerAuthorization:
		tr = t.upstream.Clone()
		t.upstream = tr
		routed.Transport = t
	default:
		return nil, ErrConfiguration
	}
	if tr.Proxy != nil || tr.DialContext == nil || tr.DialTLSContext != nil || tr.DialTLS != nil {
		return nil, ErrConfiguration
	}
	dial := tr.DialContext
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dial(ctx, network, address.String())
	}
	tr.DisableKeepAlives = true
	defer tr.CloseIdleConnections()
	return routed.Do(req)
}
