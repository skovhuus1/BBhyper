package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
	"virtualization-platform/storage-engine"
)

func TestAutomaticStorageBalancing(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_VM_POWER_DB")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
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
	value := func(query string, args ...any) string {
		t.Helper()
		var result string
		must(db.QueryRow(ctx, query, args...).Scan(&result))
		return result
	}
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := db.Exec(ctx, query, args...)
		must(err)
	}
	org := value("INSERT INTO organizations (name) VALUES ('Automatic balancing lab') RETURNING id::text")
	actor := auth.User{OrganizationID: org, ID: value(`INSERT INTO users (organization_id,email,password_hash)
		VALUES ($1,$2,'test') RETURNING id::text`, org, "balance-"+org+"@example.org")}
	site := value("INSERT INTO datacenters (organization_id,name) VALUES ($1,'Balancing lab') RETURNING id::text", org)
	host := value(`INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,
		hostname,version,kernel,capabilities,status,last_attempt,last_contact)
		VALUES ($1,$2,gen_random_uuid(),'Balancing host','https://fixture.invalid','fixture','1','6.12',
		'{"vmStorageMove":true,"zfs":{"state":"available","vmPolicies":true,"pools":[
			{"name":"full","guid":"1","health":"ONLINE","vmVolumeAvailableBytes":3221225472,"vmPlacement":{"vdevFailures":1}},
			{"name":"solo","guid":"2","health":"ONLINE","vmVolumeAvailableBytes":68719476736,"vmPlacement":{"vdevFailures":0}},
			{"name":"mirror","guid":"3","health":"ONLINE","vmVolumeAvailableBytes":8589934592,"vmPlacement":{"vdevFailures":1}}
		]}}','reachable',now(),now()) RETURNING id::text`, org, site)
	service := &Service{db: db}
	policy, err := service.SaveVMStoragePolicy(ctx, actor, VMStoragePolicy{ID: compute.NewID(), Name: "Protected",
		Requirements: storage.VMStorageRequirements{VMStorageConstraints: storage.VMStorageConstraints{
			Media: storage.VMStorageAny, VdevFailures: 1, MinimumFreeGiB: 4,
		}}})
	must(err)
	assignment := policy.placement("1").Policy
	revision := strings.Repeat("a", 64)
	diskBytes := int64(8 << 30)
	observe := func(id, status string, observed time.Time) {
		t.Helper()
		vm := agent.Resource{Kind: "vm", ExternalID: id, Name: "Guest", Status: status,
			TotalDisk: &diskBytes, SystemDiskZFSPoolGUID: "1", ConfigurationRevision: revision, StoragePolicy: assignment}
		exec(`INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at) VALUES ($1,'vm',$2,$3,$4)
			ON CONFLICT (host_id,kind,external_id) DO UPDATE SET observed_state=EXCLUDED.observed_state,observed_at=EXCLUDED.observed_at`,
			host, id, vm, observed)
	}
	vm := compute.NewID()
	observe(vm, "stopped", time.Now())
	expectQueue := func(want bool) {
		t.Helper()
		got, err := service.scheduleStorageBalance(ctx)
		must(err)
		if got != want {
			t.Fatalf("scheduled move = %t, want %t", got, want)
		}
	}
	expectQueue(false)
	policy.AutomaticBalancing = true
	policy.Requirements.MinimumFreeGiB = 2
	policy, err = service.SaveVMStoragePolicy(ctx, actor, policy)
	must(err)
	expectQueue(false)
	exec(`INSERT INTO role_assignments(user_id,role_id,scope_kind,scope_id) VALUES ($1,'storage-admin','organization',$2)`, actor.ID, org)
	observe(vm, "running", time.Now())
	expectQueue(false)
	observe(vm, "stopped", time.Now().Add(-3*time.Minute))
	expectQueue(false)
	observe(vm, "stopped", time.Now())
	type scheduleResult struct {
		queued bool
		err    error
	}
	schedules := make(chan scheduleResult, 3)
	for range cap(schedules) {
		go func() {
			queued, err := service.scheduleStorageBalance(ctx)
			schedules <- scheduleResult{queued, err}
		}()
	}
	queued := 0
	for range cap(schedules) {
		result := <-schedules
		must(result.err)
		if result.queued {
			queued++
		}
	}
	if queued != 1 {
		t.Fatalf("concurrent schedulers queued %d moves, want one", queued)
	}
	expectQueue(false)
	moveID := value(`SELECT id::text FROM jobs WHERE host_id=$1 AND kind='vm.storage.move' AND request->>'vmId'=$2`, host, vm)
	next := func(id string) Detail {
		t.Helper()
		job, lease, err := service.claim(ctx, MoveVMStorage)
		must(err)
		if job.ID != id {
			t.Fatalf("claimed %s, expected %s", job.ID, id)
		}
		must(service.execute(ctx, job, lease))
		detail, err := service.Get(ctx, org, id)
		must(err)
		return detail
	}
	calls := 0
	service.moveVMStorage = func(_ context.Context, jobOrg, jobHost, id string, input compute.StorageMoveSpec) (compute.StorageMoveStatus, error) {
		calls++
		if jobOrg != org || jobHost != host || id != moveID || input.VMID != vm || input.DestinationPoolGUID != "3" ||
			input.Requirements.VMStorageConstraints != assignment.Constraints {
			return compute.StorageMoveStatus{}, errors.New("balancer dispatched a different identity or lost the assigned policy")
		}
		return compute.StorageMoveStatus{State: "completed", Move: compute.StorageMoveReceipt{
			OperationID: id, PreviousRevision: input.Revision, Source: storage.VMVolumeRef{PoolGUID: "1", VolumeGUID: "10"},
			Destination: storage.VMVolumeRef{PoolGUID: "3", VolumeGUID: "30"}, CheckpointGUID: "500", SourceReleased: true,
		}}, nil
	}
	paused := next(moveID)
	var request preparedStorageMove
	must(json.Unmarshal(paused.Request, &request))
	if paused.Status != "recovery_required" || paused.ErrorCode != storage.VMStorageCapacity || calls != 0 ||
		request.AutomaticPolicyRevision != policy.Revision || request.Requirements.VMStorageConstraints != assignment.Constraints {
		t.Fatalf("automatic movement was not paused with the historical policy: %+v, agent calls %d", paused, calls)
	}
	expectQueue(false)
	exec(`UPDATE host_connections SET capabilities=jsonb_set(capabilities,'{zfs,pools,2,vmVolumeAvailableBytes}','51539607552') WHERE id=$1`, host)
	must(service.ResumeVMStorageMove(ctx, actor, moveID))
	if completed := next(moveID); completed.Status != "completed" || calls != 1 {
		t.Fatalf("automatic move did not complete under the same ID: %+v, agent calls %d", completed, calls)
	}
	expectQueue(false)
	second := compute.NewID()
	observe(second, "stopped", time.Now())
	expectQueue(true)
	secondID := value(`SELECT id::text FROM jobs WHERE host_id=$1 AND kind='vm.storage.move' AND request->>'vmId'=$2`, host, second)
	exec(`DELETE FROM role_assignments WHERE user_id=$1 AND scope_kind='organization'`, actor.ID)
	if stopped := next(secondID); stopped.Status != "failed" || stopped.ErrorCode != storageBalanceChanged || calls != 1 {
		t.Fatalf("automatic movement proceeded after revocation: %+v, agent calls %d", stopped, calls)
	}
	expectQueue(false)
}
