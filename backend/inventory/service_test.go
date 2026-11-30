package inventory

import (
	"context"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"virtualization-platform/backend/providers"
)

func TestProviderDiscoveryContracts(t *testing.T) {
	for _, tt := range []struct {
		kind      providers.Kind
		auth      string
		paths     []string
		resources string
		want      string
	}{
		{providers.PVE, "PVEAPIToken=test@pve!inventory=example", []string{"/version", "/cluster/status", "/cluster/resources"}, `[{"id":"qemu/100","type":"qemu","name":"linux","node":"node","vmid":100,"status":"running"}]`, "vm"},
		{providers.PDM, "PDMAPIToken=test@pve!inventory:example", []string{"/version", "/remotes/remote"}, `[{"id":"pve-prod","type":"pve","token":"ignored"}]`, "remote"},
		{providers.PBS, "PBSAPIToken=test@pve!inventory:example", []string{"/version", "/admin/datastore"}, `[{"store":"backups"}]`, "backup-datastore"},
	} {
		t.Run(string(tt.kind), func(t *testing.T) {
			var paths []string
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.Header.Get("Authorization") != tt.auth {
					t.Error("unexpected discovery method or authorization format")
				}
				path := r.URL.Path[len("/api2/json"):]
				paths = append(paths, path)
				switch path {
				case "/version":
					fmt.Fprint(w, `{"data":{"version":"1.0"}}`)
				case "/cluster/status":
					fmt.Fprint(w, `{"data":[{"type":"cluster","name":"lab"}]}`)
				default:
					fmt.Fprintf(w, `{"data":%s}`, tt.resources)
				}
			}))
			defer server.Close()
			ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
			result, err := discover(context.Background(), tt.kind, server.URL, credential{TokenID: "test@pve!inventory", TokenSecret: "example", CA: string(ca)})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(paths, tt.paths) || len(result.Resources) != 1 || result.Resources[0].Kind != tt.want {
				t.Fatalf("unexpected paths or observed records: %v, %v", paths, result.Resources)
			}
		})
	}
}
