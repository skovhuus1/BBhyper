package jobs

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
)

func testPowerLoop(t *testing.T, ctx context.Context, s *Service, fleet string, actor auth.User) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("BBHYPER_STANDBY_DIR", dir)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	execSQL := func(q string, args ...any) { t.Helper(); _, err := s.db.Exec(ctx, q, args...); must(err) }
	const path = "/redfish/v1/Systems/worker"
	const target = path + "/Actions/ComputerSystem.Reset"
	system := compute.NewID()
	var off atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == path {
			power := "On"
			if off.Load() {
				power = "Off"
			}
			json.NewEncoder(w).Encode(map[string]any{"@odata.id": path, "UUID": system, "SystemType": "Physical", "PowerState": power, "PowerRestorePolicy": "AlwaysOff", "Actions": map[string]any{"#ComputerSystem.Reset": map[string]any{"target": target, "ResetType@Redfish.AllowableValues": []string{"GracefulShutdown", "On"}}}})
			return
		}
		var req struct{ ResetType string }
		if r.Method != "POST" || r.URL.Path != target || json.NewDecoder(r.Body).Decode(&req) != nil {
			w.WriteHeader(400)
			return
		}
		switch req.ResetType {
		case "On":
			off.Store(false)
		case "GracefulShutdown":
			off.Store(true)
		default:
			w.WriteHeader(400)
			return
		}
		w.WriteHeader(202)
	}))
	defer server.Close()
	execSQL(`UPDATE host_connections SET status='reachable',last_contact=now(),capabilities='{"installationRole":"compute"}',quorum_observation='confirmed' WHERE cluster_id=$1`, fleet)
	execSQL(`UPDATE host_resources SET observed_state=observed_state||'{"memoryBytes":1073741824}' WHERE kind='host'`)
	var host, agent string
	must(s.db.QueryRow(ctx, `SELECT id::text,agent_id::text FROM host_connections WHERE cluster_id=$1 ORDER BY id DESC LIMIT 1`, fleet).Scan(&host, &agent))
	cfg, err := json.Marshal(map[string]any{"agent": agent, "statelessNonVoter": true, "secret": "fixture", "validUntil": time.Now().Add(time.Hour), "ca": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})), "target": map[string]string{"origin": server.URL, "systemPath": path, "username": "fixture", "systemUuid": system, "clusterId": fleet}})
	must(err)
	must(os.WriteFile(filepath.Join(dir, agent+".json"), cfg, 0600))
	execSQL(`INSERT INTO role_assignments(user_id,role_id,scope_kind,scope_id) VALUES($1,'super-admin','organization',$2)`, actor.ID, actor.OrganizationID)
	execSQL(`INSERT INTO cluster_policy(cluster_id,actor_id,mode,reserve_mib,consolidate) VALUES($1,$2,'automatic',8192,true)`, fleet, actor.ID)
	evaluate := func() {
		execSQL("UPDATE cluster_policy SET checked_at='-infinity' WHERE cluster_id=$1", fleet)
		must(s.evaluatePolicy(ctx))
	}
	tick := func() {
		execSQL("UPDATE worker_power SET checked_at='-infinity' WHERE cluster_id=$1", fleet)
		must(s.reconcileWorker(ctx))
	}
	evaluate()
	tick()
	tick()
	tick()
	if !off.Load() {
		t.Fatal("empty worker did not enter standby")
	}
	execSQL(`UPDATE host_connections SET status='unreachable' WHERE id=$1`, host)
	execSQL(`UPDATE host_resources SET observed_state=observed_state||'{"memoryBytes":7516192768}' WHERE kind='host' AND host_id<>$1`, host)
	evaluate()
	tick()
	if off.Load() {
		t.Fatal("capacity demand did not wake worker")
	}
	execSQL(`UPDATE host_connections SET status='reachable',last_contact=now() WHERE id=$1`, host)
	tick()
	var remaining int
	must(s.db.QueryRow(ctx, "SELECT count(*) FROM worker_power").Scan(&remaining))
	if remaining != 0 {
		t.Fatal("power reservation not released")
	}
	execSQL("DELETE FROM cluster_policy WHERE cluster_id=$1", fleet)
	execSQL("DELETE FROM role_assignments WHERE user_id=$1 AND role_id='super-admin'", actor.ID)
}
