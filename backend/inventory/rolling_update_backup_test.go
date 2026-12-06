package inventory

import (
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
)

func TestRollingUpdateVerifiesBackupReportWithCurrentAndEarlierAgents(t *testing.T) {
	tests := []struct {
		name        string
		digestError string
		changed     bool
		want        bool
		listReads   int
		legacyReads int
	}{
		{name: "manifest-bound report", want: true, listReads: 1},
		{name: "earlier catalog with stable manifest", digestError: "invalid_backup_catalog", want: true, listReads: 2, legacyReads: 1},
		{name: "earlier catalog after manifest change", digestError: "invalid_backup_catalog", changed: true, listReads: 2, legacyReads: 1},
		{name: "current catalog integrity refusal", digestError: "backup_catalog_integrity", listReads: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, node, vm, point := compute.NewID(), compute.NewID(), compute.NewID(), compute.NewID()
			reportID := compute.NewID()
			digest := strings.Repeat("a", 64)
			now := time.Now().UTC()
			reads := make(chan backup.CatalogQuery, 5)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var query backup.CatalogQuery
				if err := json.NewDecoder(r.Body).Decode(&query); err != nil || !query.Valid() ||
					r.Method != http.MethodPut || r.URL.Path != "/v1/backup-catalog/"+node || query.RepositoryID != repo {
					t.Errorf("unexpected catalog request: %+v, %v", query, err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				priorReads := len(reads)
				reads <- query
				result := backup.Catalog{RepositoryID: repo, PointID: query.PointID}
				if query.PointID == "" {
					manifest := digest
					if tt.changed && priorReads > 0 {
						manifest = strings.Repeat("b", 64)
					}
					if query.VMID != vm {
						t.Errorf("latest backup belongs to the wrong VM: %+v", query)
					}
					result.Points = []backup.PointSummary{{
						ID: point, VMID: vm, CreatedAt: &now, Readable: true, VirtualBytes: 1, ManifestSHA256: manifest,
					}}
				} else {
					if query.PointID != point || (query.ExpectedManifestSHA256 != "" && query.ExpectedManifestSHA256 != digest) {
						t.Errorf("report lookup used a different point or manifest: %+v", query)
					}
					if query.ExpectedManifestSHA256 != "" && tt.digestError != "" {
						w.WriteHeader(http.StatusBadRequest)
						_ = json.NewEncoder(w).Encode(agent.VMError{Code: tt.digestError})
						return
					}
					result.Reports = []backup.CatalogReport{{
						ID: reportID, StartedAt: now, FinishedAt: now, BackupCompleted: true, IntegrityVerified: true,
						BootVerified: true, GuestAgentVerified: true, RestoreTested: true, CleanupCompleted: true,
						ApplicationHealthStatus: "passed",
					}}
				}
				if err := json.NewEncoder(w).Encode(result); err != nil {
					t.Errorf("return catalog response: %v", err)
				}
			}))
			defer server.Close()
			trust := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
			token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
			client, err := agent.NewClient(server.URL, token, trust, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			got := rollingBackupVerified(t.Context(), client, node, vm, []backup.RepositorySummary{{ID: repo, Available: true}})
			if got != tt.want {
				t.Fatalf("rolling backup verified = %t, want %t", got, tt.want)
			}
			var lists, legacy int
			for len(reads) != 0 {
				read := <-reads
				switch {
				case read.PointID == "":
					lists++
				case read.ExpectedManifestSHA256 == "":
					legacy++
				}
			}
			if lists != tt.listReads || legacy != tt.legacyReads {
				t.Fatalf("catalog reads: latest=%d and earlier report=%d, want %d and %d", lists, legacy, tt.listReads, tt.legacyReads)
			}
		})
	}
}
