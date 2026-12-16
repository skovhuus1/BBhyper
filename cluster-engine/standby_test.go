package cluster

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestWorkerStandby(t *testing.T) {
	const id = "10101010-1010-4010-8010-101010101010"
	const path = "/redfish/v1/Systems/compute"
	const target = path + "/Actions/ComputerSystem.Reset"
	var lock sync.Mutex
	power := "On"
	calls := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lock.Lock()
		defer lock.Unlock()
		username, password, ok := r.BasicAuth()
		if !ok || username != "fixture" || password != "fixture" {
			w.WriteHeader(401)
			return
		}
		if r.Method == "GET" && r.URL.Path == path {
			json.NewEncoder(w).Encode(redfishSystem{Path: path, UUID: id, SystemType: "Physical", PowerState: power, PowerRestorePolicy: "AlwaysOff", Actions: map[string]redfishResetAction{"#ComputerSystem.Reset": {Target: target, ResetValues: []string{"On", "GracefulShutdown"}}}})
			return
		}
		var req struct{ ResetType string }
		if r.Method != "POST" || r.URL.Path != target || json.NewDecoder(r.Body).Decode(&req) != nil {
			w.WriteHeader(400)
			return
		}
		switch req.ResetType {
		case "On":
			power = "On"
		case "GracefulShutdown":
			power = "Off"
		default:
			w.WriteHeader(400)
			return
		}
		calls++
		w.WriteHeader(202)
	}))
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	c, err := newRedfishClient(id, redfishTarget{ClusterID: id, Origin: server.URL, SystemPath: path, SystemUUID: id, Username: "fixture"}, roots, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	defer c.client.CloseIdleConnections()
	for _, wake := range []bool{false, true} {
		for i := range 3 {
			confirmed, err := c.workerPower(context.Background(), wake)
			if err != nil || confirmed != (i != 0) {
				t.Fatal(wake, i, err)
			}
		}
	}
	lock.Lock()
	defer lock.Unlock()
	if calls != 2 || power != "On" {
		t.Fatal(calls, power)
	}
}
