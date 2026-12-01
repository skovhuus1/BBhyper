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
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
	"virtualization-platform/container-engine"
	"virtualization-platform/migrations"
)

func TestContainerJobQueue(t *testing.T) {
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
	value := func(query string, args ...any) string {
		t.Helper()
		var result string
		must(db.QueryRow(ctx, query, args...).Scan(&result))
		return result
	}
	org := value("INSERT INTO organizations (name) VALUES ('LXC job fixture') RETURNING id::text")
	actor := auth.User{OrganizationID: org,
		ID: value("INSERT INTO users (organization_id,email,password_hash) VALUES ($1,'container-queue@example.test','test') RETURNING id::text", org)}
	foreign := actor
	foreign.OrganizationID = value("INSERT INTO organizations (name) VALUES ('Other LXC fixture') RETURNING id::text")
	datacenter := value("INSERT INTO datacenters (organization_id,name) VALUES ($1,'LXC fixture') RETURNING id::text", org)
	host := value(`INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,
		hostname,version,kernel,capabilities,status,last_attempt,last_contact)
		VALUES ($1,$2,gen_random_uuid(),'LXC host','https://fixture.invalid','fixture','1','6.12',
		'{"lxc":{"available":true},"containerManagement":true,"containerTemplates":["local"]}','reachable',now(),now()) RETURNING id::text`, org, datacenter)
	source, destination, privileged := compute.NewID(), compute.NewID(), compute.NewID()
	for _, row := range []struct {
		id         string
		privileged bool
	}{{source, false}, {privileged, true}} {
		value(`INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at)
			VALUES ($1,'container',$2,jsonb_build_object('containerManaged', true, 'containerPrivileged',$3::boolean),now())
			RETURNING id::text`, host, container.InventoryPrefix+row.id, row.privileged)
	}
	request := container.Request{Action: container.Clone, Source: source, Name: "Cloned container"}
	polls := 0
	service := &Service{db: db, containerJob: func(_ context.Context, organization, hostID, id string, input container.JobInput) (container.JobStatus, error) {
		if organization != org || hostID != host || id != destination || input.ContainerID != destination || input.Request != request {
			t.Fatal("resumed operation changed identity or request")
		}
		polls++
		switch polls {
		case 1:
			return container.JobStatus{State: "pending"}, nil
		case 2:
			return container.JobStatus{State: "failed", ErrorCode: container.JobUnknown}, nil
		default:
			if input.Attempt != 2 {
				t.Fatal("resumed job did not advance its host attempt")
			}
			return container.JobStatus{State: "completed", Result: &container.Result{ID: destination, State: "stopped"}}, nil
		}
	}}
	power := container.Request{Action: container.Start}
	if _, err := service.SubmitContainer(ctx, foreign, host, compute.NewID(), source, power); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-organization request: %v", err)
	}
	if _, err := service.SubmitContainer(ctx, actor, host, compute.NewID(), privileged, power); !errors.Is(err, ErrContainerPrivilege) {
		t.Fatalf("unauthorized privilege: %v", err)
	}
	_, err = service.SubmitContainer(ctx, actor, host, destination, destination, request)
	must(err)
	advance := func(want string) {
		t.Helper()
		_, err := db.Exec(ctx, "UPDATE jobs SET available_at=now() WHERE id=$1", destination)
		must(err)
		job, lease, err := service.claim(ctx, ChangeContainer)
		must(err)
		must(service.execute(ctx, job, lease))
		if got := value("SELECT status FROM jobs WHERE id=$1", destination); got != want {
			t.Fatalf("want %s, got %s", want, got)
		}
	}
	advance("queued")
	if got := value("SELECT phase FROM jobs WHERE id=$1", destination); got != containerOnHost {
		t.Fatalf("pending host operation phase: %s", got)
	}
	advance("recovery_required")
	for _, id := range []string{source, destination} {
		if got := value("SELECT count(*)::text FROM container_job_reservations WHERE container_id=$1", id); got != "1" {
			t.Fatalf("unresolved operation lost its reservation for %s", id)
		}
	}
	if _, err := service.SubmitContainer(ctx, actor, host, compute.NewID(), source, power); !errors.Is(err, ErrContainerBusy) {
		t.Fatalf("active clone did not reserve the source: %v", err)
	}
	must(service.ResumeContainer(ctx, actor, destination))
	advance("completed")
	_, err = service.SubmitContainer(ctx, actor, host, compute.NewID(), source, power)
	must(err)
}
