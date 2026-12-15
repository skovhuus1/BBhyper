package jobs

import (
	"io"
	"log/slog"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
)

func TestReplicationDelayAlerts(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_VM_POWER_DB")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := pgxpool.New(ctx, dsn)
	must(err)
	defer db.Close()
	must(migrations.Apply(ctx, db, slog.New(slog.NewTextHandler(io.Discard, nil))))
	service := &Service{db: db}
	query := func(sql string, args ...any) string {
		t.Helper()
		var result string
		must(db.QueryRow(ctx, sql, args...).Scan(&result))
		return result
	}
	exec := func(sql string, args ...any) { t.Helper(); _, err := db.Exec(ctx, sql, args...); must(err) }
	org := query("INSERT INTO organizations(name) VALUES ('delay fixture') RETURNING id::text")
	site := query("INSERT INTO datacenters(organization_id,name) VALUES ($1,'replication') RETURNING id::text", org)
	user := query("INSERT INTO users(organization_id,email,password_hash) VALUES ($1,gen_random_uuid()::text||'@example.org','fixture') RETURNING id::text", org)
	host := func(name string) string {
		return query(`INSERT INTO host_connections(organization_id,datacenter_id,agent_id,name,endpoint,hostname,version,kernel,capabilities,status,last_attempt,last_contact)
 VALUES ($1,$2,gen_random_uuid(),$3,'https://'||$3||'.invalid',$3,'1','6.12','{}','reachable',now(),now()) RETURNING id::text`, org, site, name)
	}
	source, target, vm, store := host("primary"), host("secondary"), compute.NewID(), compute.NewID()
	local := query(`INSERT INTO local_replication_plans(organization_id,host_id,vm_id,destination_store_id,actor_id,enabled,interval_minutes,rpo_minutes)
 VALUES($1,$2,$3,$4,$5,true,5,10) RETURNING id::text`, org, source, vm, store, user)
	peer := query(`INSERT INTO peer_replication_plans(organization_id,source_host_id,vm_id,source_store_id,destination_host_id,destination_store_id,actor_id,enabled,allow_live,interval_minutes,rpo_minutes)
 VALUES($1,$2,$3,gen_random_uuid(),$4,$5,$6,true,false,5,10) RETURNING id::text`, org, source, vm, target, store, user)
	check := func(expected string) {
		t.Helper()
		must(service.observeReplicationDelays(ctx))
		got := query(`SELECT COALESCE(string_agg(kind,',' ORDER BY kind),'') FROM alerts WHERE organization_id=$1 AND resolved_at IS NULL`, org)
		if got != expected {
			t.Fatalf("expected %q, got %q", expected, got)
		}
	}
	check("")
	exec("UPDATE local_replication_plans SET monitoring_since=now()-interval '11 minutes' WHERE id=$1", local)
	exec("UPDATE peer_replication_plans SET monitoring_since=now()-interval '11 minutes' WHERE id=$1", peer)
	for range 2 {
		check("replication.local-delayed,replication.peer-delayed")
	}
	if n := query("SELECT count(*)::text FROM alerts WHERE organization_id=$1", org); n != "2" {
		t.Fatal("duplicate delay alerts")
	}
	exec(`INSERT INTO jobs(id,organization_id,actor_id,host_id,kind,request,status,result)
 VALUES(gen_random_uuid(),$1,$2,$3,'vm.storage.replicate',jsonb_build_object('vmId',$4::text,'destinationStoreId',$5::text),'completed',jsonb_build_object('capturedAt',now()))`, org, user, source, vm, store)
	check("replication.peer-delayed")
	exec("UPDATE peer_replication_plans SET enabled=false WHERE id=$1", peer)
	check("")
	exec("UPDATE peer_replication_plans SET enabled=true WHERE id=$1", peer)
	check("")
	exec(`INSERT INTO jobs(id,organization_id,actor_id,host_id,kind,request,status,result)
 VALUES(gen_random_uuid(),$1,$2,$3,'vm.storage.replicate-peer',jsonb_build_object('vmId',$4::text,'destinationStoreId',$5::text,'destinationHostId',$6::text),
 'completed',jsonb_build_object('receipt',jsonb_build_object('capturedAt',now()-interval '20 minutes')))`, org, user, source, vm, store, target)
	check("replication.peer-delayed")
	exec("DELETE FROM peer_replication_plans WHERE id=$1", peer)
	exec("DELETE FROM local_replication_plans WHERE id=$1", local)
	check("")
}
