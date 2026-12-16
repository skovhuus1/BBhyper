package api

import (
	"net/http/httptest"
	"testing"
)

func TestWebOriginACME(t *testing.T) {
	const host = "panel.example.test"
	if !exactWebDomain(host, host+"\n") {
		t.Fatal("configured DNS name rejected")
	}
	for _, bad := range []string{"*.example.test", "panel.example.test:443", "panel.example.test.attacker", "127.0.0.1", "example..test", "-a.example", "a.test/path", "a.test\nb.test"} {
		if exactWebDomain(bad, host) || (bad != "panel.example.test.attacker" && exactWebDomain(bad, bad)) {
			t.Errorf("accepted %q", bad)
		}
	}
	s := &Server{origin: "https://192.0.2.1", secure: true}
	r := httptest.NewRequest("POST", s.origin+"/", nil)
	r.Header.Set("Origin", s.origin)
	if !s.webOrigin(r) {
		t.Fatal("management origin rejected")
	}
	r.Header.Add("Origin", "https://"+host)
	if s.webOrigin(r) {
		t.Fatal("multiple origins accepted")
	}
	r.Header.Set("Origin", "https://"+host)
	if s.webOrigin(r) {
		t.Fatal("DNS origin accepted for IP host")
	}
}
