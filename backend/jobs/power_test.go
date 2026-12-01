package jobs

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
)

func TestVMPowerQueue(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_VM_POWER_DB")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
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
	id := func(sql string, args ...any) string {
		t.Helper()
		var id string
		must(db.QueryRow(ctx, sql, args...).Scan(&id))
		return id
	}
	org := id("INSERT INTO organizations (name) VALUES ('power lab') RETURNING id::text")
	other := id("INSERT INTO organizations (name) VALUES ('other power lab') RETURNING id::text")
	actor := auth.User{OrganizationID: org, ID: id("INSERT INTO users (organization_id,email,password_hash) VALUES ($1,'power-test@example.org','test') RETURNING id::text", org)}
	foreign := auth.User{OrganizationID: other, ID: id("INSERT INTO users (organization_id,email,password_hash) VALUES ($1,'power-other@example.org','test') RETURNING id::text", other)}
	site := id("INSERT INTO datacenters (organization_id,name) VALUES ($1,'power') RETURNING id::text", org)
	host := id(`INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,
		hostname,version,kernel,capabilities,status,last_attempt,last_contact)
		VALUES ($1,$2,gen_random_uuid(),'Power host','https://fixture.invalid','fixture','1','6.12','{"vmPower":true,"vmEdit":true}','reachable',now(),now()) RETURNING id::text`, org, site)
	vm := compute.NewID()
	id(`INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at)
		VALUES ($1,'vm',$2,'{"status":"stopped"}',now()) RETURNING id::text`, host, vm)
	jobID := compute.NewID()
	change := PowerRequest{VMID: vm, Action: compute.PowerStart}
	service := &Service{db: db, powerVM: func(_ context.Context, organization, target, guest string, input agent.PowerInput) (agent.VMResult, error) {
		if organization != org || target != host || guest != vm || input.OperationID != jobID || input.Action != compute.PowerStart {
			t.Fatal("job reached the wrong target or operation")
		}
		return agent.VMResult{ID: vm, State: "running"}, nil
	}}
	first, err := service.SubmitPower(ctx, actor, "", jobID, change, false)
	must(err)
	if first.HostID != host || first.Kind != PowerVM || first.Status != "queued" {
		t.Fatalf("unexpected job: %+v", first)
	}
	_, err = service.SubmitPower(ctx, actor, host, jobID, change, false)
	must(err)
	_, err = service.SubmitPower(ctx, foreign, "", compute.NewID(), change, false)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign VM request: %v", err)
	}
	_, err = service.SubmitPower(ctx, actor, host, compute.NewID(), PowerRequest{VMID: vm, Action: compute.PowerForceStop}, false)
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("missing destructive confirmation: %v", err)
	}
	_, err = service.SubmitPower(ctx, actor, host, compute.NewID(), PowerRequest{VMID: vm, Action: compute.PowerForceStop}, true)
	if !errors.Is(err, ErrPowerBusy) {
		t.Fatalf("competing operation on the VM: %v", err)
	}
	editID := compute.NewID()
	original := compute.Definition{ID: vm, Version: compute.Version, Name: "Power fixture", VCPUs: 1, MemoryMiB: 256, DiskGiB: 2}
	editor := VMEditRequest{VMID: vm, VMEdit: agent.VMEdit{Name: "Edited fixture", VCPUs: 2, MemoryMiB: 512, Revision: original.Revision()}}
	if _, err := service.SubmitEditVM(ctx, actor, host, editID, editor); !errors.Is(err, ErrPowerBusy) {
		t.Fatalf("edit entered an active power operation: %v", err)
	}
	_, err = service.SubmitPower(ctx, actor, host, jobID, PowerRequest{VMID: vm, Action: compute.PowerShutdown}, false)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("operation identifier bound to altered action: %v", err)
	}
	claimed, lease, err := service.claim(ctx, PowerVM)
	must(err)
	must(service.execute(ctx, claimed, lease))
	detail, err := service.Get(ctx, org, jobID)
	must(err)
	if detail.Status != "completed" || len(detail.Events) != 3 || detail.Events[0].Status != "queued" || detail.Events[2].Status != "completed" {
		t.Fatalf("unexpected persisted lifecycle: %+v", detail)
	}
	second, err := service.SubmitPower(ctx, actor, host, jobID, change, false)
	must(err)
	if second.Status != "completed" {
		t.Fatalf("a replay requeued a completed job: %+v", second)
	}
	service.editVM = func(_ context.Context, organization, target, guest string, input agent.VMEditInput) (agent.VMEditResult, error) {
		if organization != org || target != host || guest != vm || input.OperationID != editID || input.VMEdit != editor.VMEdit {
			t.Fatal("worker received a different edit")
		}
		return agent.VMEditResult{ID: guest, Revision: compute.Definition{ID: guest, LastEditID: input.OperationID}.Revision()}, nil
	}
	_, err = service.SubmitEditVM(ctx, actor, host, editID, editor)
	must(err)
	if _, err := service.SubmitPower(ctx, actor, host, compute.NewID(), change, false); !errors.Is(err, ErrPowerBusy) {
		t.Fatalf("power entered while edit was queued: %v", err)
	}
	claimed, lease, err = service.claim(ctx, EditVM)
	must(err)
	must(service.execute(ctx, claimed, lease))
	detail, err = service.Get(ctx, org, editID)
	must(err)
	if detail.Status != "completed" || detail.Kind != EditVM || len(detail.Events) != 3 {
		t.Fatalf("unexpected edit job: %+v", detail)
	}
}
