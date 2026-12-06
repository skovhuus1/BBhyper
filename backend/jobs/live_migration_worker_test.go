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

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
)

func TestLiveMigrationFlowPostgreSQLWorkerResumesLease(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_VM_POWER_DB")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	config, err := pgxpool.ParseConfig(dsn)
	must(err)
	admin, err := pgxpool.NewWithConfig(ctx, config)
	must(err)
	defer admin.Close()
	schema := "bbh_live_migration_" + strings.ReplaceAll(compute.NewID(), "-", "")
	identifier := pgx.Identifier{schema}.Sanitize()
	_, err = admin.Exec(ctx, "CREATE SCHEMA "+identifier)
	must(err)
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		if _, err := admin.Exec(cleanup, "DROP SCHEMA "+identifier+" CASCADE"); err != nil {
			t.Errorf("remove live migration test schema: %v", err)
		}
	}()
	isolated := config.Copy()
	isolated.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(ctx, isolated)
	must(err)
	defer db.Close()
	must(migrations.Apply(ctx, db, slog.New(slog.NewTextHandler(io.Discard, nil))))
	id := func(query string, args ...any) string {
		t.Helper()
		var value string
		must(db.QueryRow(ctx, query, args...).Scan(&value))
		return value
	}
	org := id("INSERT INTO organizations (name) VALUES ('Live migration') RETURNING id::text")
	other := id("INSERT INTO organizations (name) VALUES ('Other organization') RETURNING id::text")
	actor := auth.User{OrganizationID: org,
		ID: id("INSERT INTO users (organization_id,email,password_hash) VALUES ($1,'operator@example.test','fixture') RETURNING id::text", org)}
	register := func(organization, nodeID, name string) string {
		t.Helper()
		return id(`WITH location AS (INSERT INTO datacenters (organization_id,name) VALUES ($1,$3) RETURNING id)
			INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,
				hostname,version,kernel,capabilities,status,last_attempt,last_contact)
			SELECT $1,id,$2,$3,'https://'||$3||'.fixture.invalid',$3,'0.1.0','6.12','{"vmPower":true,"vmCreate":true}',
				'reachable',now(),now() FROM location RETURNING id::text`, organization, nodeID, name)
	}
	fixture := newLiveMigrationFlowFixture(t)
	move := fixture.request.Preparation.Handoff
	source := register(org, move.Previous.Owner.NodeID, "source")
	destination := register(org, move.Destination.NodeID, "destination")
	foreign := register(other, compute.NewID(), "foreign")
	vm := agent.Resource{ExternalID: move.Previous.VM.ID, Status: "running", ConfigurationRevision: fixture.request.Preparation.DefinitionRevision}
	_, err = db.Exec(ctx, `INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at)
		VALUES ($1,'vm',$2,$3,now())`, source, move.Previous.VM.ID, vm)
	must(err)
	var sessions int
	var quorum liveMigrationQuorum = fixture
	var providerFailure error
	worker := func() *Service {
		return New(db, nil, nil, nil, nil, nil, nil, nil, NativeWorkerOperations{
			LiveMigration: func(_ context.Context, organization, from, to string, request LiveMigrationRequest) (LiveMigrationFlow, func(), error) {
				if organization != org || from != source || to != destination || request != fixture.request {
					t.Fatal("worker resolved a different organization, host or request")
				}
				sessions++
				if providerFailure != nil {
					return LiveMigrationFlow{}, nil, providerFailure
				}
				return LiveMigrationFlow{Quorum: quorum, Source: fixture, Destination: fixture}, nil, nil
			},
		})
	}
	first := worker()
	if _, err := first.SubmitLiveMigration(ctx, actor, source, foreign, fixture.request); !errors.Is(err, ErrNotFound) {
		t.Fatalf("accepted a destination from another organization: %v", err)
	}
	originalRequest := fixture.request
	fixture.request.Preparation.Handoff.ID = compute.NewID()
	queued, err := first.SubmitLiveMigration(ctx, actor, source, destination, fixture.request)
	must(err)
	must(first.CancelLiveMigration(ctx, actor, queued.ID))
	must(first.CancelLiveMigration(ctx, actor, queued.ID))
	if detail, err := first.Get(ctx, org, queued.ID); err != nil || detail.Status != "canceled" || sessions != 0 {
		t.Fatalf("cancelling an unclaimed job started a migration: %s, %v", detail.Status, err)
	}
	fixture.request.Preparation.Handoff.ID = compute.NewID()
	unconfirmed, err := first.SubmitLiveMigration(ctx, actor, source, destination, fixture.request)
	must(err)
	claimed, lease, err := first.claim(ctx, LiveMigrateVM)
	must(err)
	if claimed.ID != unconfirmed.ID {
		t.Fatalf("claimed the wrong cancellation test job: %s", claimed.ID)
	}
	// Quorum reserved the move but the original worker lost the response.
	fixture.phase = liveMigrationReserved
	fixture.discardError = errors.New("lost destination acknowledgement")
	must(first.CancelLiveMigration(ctx, actor, unconfirmed.ID))
	providerFailure = cluster.ErrConsensusUnavailable
	must(first.execute(ctx, claimed, lease))
	if detail, err := first.Get(ctx, org, unconfirmed.ID); err != nil || detail.Status != "recovery_required" ||
		detail.ErrorCode != liveMigrationCancelUnconfirmed || fixture.phase != liveMigrationReserved {
		t.Fatalf("quorum outage did not preserve the pending cancellation: %s, %s, %v", detail.Status, fixture.phase, err)
	}
	must(first.ResumeLiveMigration(ctx, actor, unconfirmed.ID))
	providerFailure = nil
	claimed, lease, err = first.claim(ctx, LiveMigrateVM)
	must(err)
	must(first.execute(ctx, claimed, lease))
	if detail, err := first.Get(ctx, org, unconfirmed.ID); err != nil || detail.Status != "recovery_required" ||
		detail.ErrorCode != liveMigrationCancelUnconfirmed || fixture.phase != "cancelling" || fixture.confirmedSourceCancel != 1 || fixture.confirmedTargetDiscard != 1 {
		t.Fatalf("an unconfirmed destination released the reservation: %s, %s, %v", detail.Status, fixture.phase, err)
	}
	if _, err := first.SubmitPower(ctx, actor, source, compute.NewID(), PowerRequest{VMID: move.Previous.VM.ID, Action: compute.PowerShutdown}, false); !errors.Is(err, ErrPowerBusy) {
		t.Fatalf("an unconfirmed cancellation allowed a competing VM operation: %v", err)
	}
	must(first.ResumeLiveMigration(ctx, actor, unconfirmed.ID))
	fixture.discardError = nil
	claimed, lease, err = first.claim(ctx, LiveMigrateVM)
	must(err)
	must(first.execute(ctx, claimed, lease))
	if detail, err := first.Get(ctx, org, unconfirmed.ID); err != nil || detail.Status != "canceled" ||
		fixture.phase != "cancelled" || fixture.confirmedSourceCancel != 2 || fixture.confirmedTargetDiscard != 2 || fixture.fenced || fixture.activations != 0 {
		t.Fatalf("resume did not finish the original cancellation: %s, %s, %v", detail.Status, fixture.phase, err)
	}
	fixture.phase = ""
	fixture.request = originalRequest
	for _, rejection := range []struct {
		err  error
		code string
	}{
		{cluster.ErrLiveMigrationSourceBootUnconfirmed, liveMigrationSourceBootMissing},
		{cluster.ErrLiveMigrationTargetBootUnconfirmed, liveMigrationTargetBootMissing},
	} {
		fixture.request.Preparation.Handoff.ID = compute.NewID()
		quorum = rejectedLiveMigrationReservation{fixture, rejection.err}
		rejected, err := first.SubmitLiveMigration(ctx, actor, source, destination, fixture.request)
		must(err)
		claimed, lease, err := first.claim(ctx, LiveMigrateVM)
		must(err)
		if claimed.ID != rejected.ID {
			t.Fatalf("claimed another job before checking heartbeat: %s", claimed.ID)
		}
		must(first.execute(ctx, claimed, lease))
		var status, code string
		var checkpointMissing bool
		must(db.QueryRow(ctx, `SELECT status,error_code,live_migration_checkpoint IS NULL FROM jobs WHERE id=$1`, rejected.ID).
			Scan(&status, &code, &checkpointMissing))
		if status != "failed" || code != rejection.code || !checkpointMissing {
			t.Fatalf("failed preflight left a live reservation: %s, %s, checkpoint missing=%t", status, code, checkpointMissing)
		}
	}
	fixture.request = originalRequest
	quorum = fixture
	sessionsBeforeMigration := sessions
	job, err := first.SubmitLiveMigration(ctx, actor, source, destination, fixture.request)
	must(err)
	if replay, err := first.SubmitLiveMigration(ctx, actor, source, destination, fixture.request); err != nil || replay.ID != job.ID {
		t.Fatalf("submission did not match the same operation: %v", err)
	}
	changed := fixture.request
	changed.Preparation.Handoff.ID = compute.NewID()
	if _, err := first.SubmitLiveMigration(ctx, actor, source, destination, changed); !errors.Is(err, ErrPowerBusy) {
		t.Fatalf("accepted a competing job for the same VM: %v", err)
	}
	claim := func(service *Service) (Job, string) {
		t.Helper()
		claimed, lease, err := service.claim(ctx, LiveMigrateVM)
		must(err)
		if claimed.ID != job.ID {
			t.Fatalf("claimed another job: %s", claimed.ID)
		}
		return claimed, lease
	}
	active, lease := claim(first)
	must(first.execute(ctx, active, lease))
	var stored LiveMigrationCheckpoint
	var state, code string
	var attempts int
	read := func() {
		t.Helper()
		must(db.QueryRow(ctx, `SELECT status,error_code,attempts,live_migration_checkpoint FROM jobs WHERE id=$1`, job.ID).
			Scan(&state, &code, &attempts, &stored))
	}
	read()
	if state != "retrying" || attempts != 0 || code != liveMigrationAwaitingSource || stored.Phase != liveMigrationTransferQueued || fixture.fenced {
		t.Fatalf("normal transfer wait lost its checkpoint or consumed an attempt: %s, %s, %d, %s", state, code, attempts, stored.Phase)
	}
	_, err = db.Exec(ctx, `UPDATE jobs SET available_at=clock_timestamp() WHERE id=$1`, job.ID)
	must(err)
	second := worker()
	stale, staleLease := claim(second)
	_, err = db.Exec(ctx, `UPDATE jobs SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1`, job.ID)
	must(err)
	cutover := stored
	cutover.Phase = liveMigrationCutover
	if err := second.saveLiveMigrationCheckpoint(ctx, stale, staleLease, stored.Phase, cutover); !errors.Is(err, errLiveMigrationLeaseLost) {
		t.Fatalf("an expired worker could still save: %v", err)
	}
	third := worker()
	running, fresh := claim(third)
	if _, err := second.loadLiveMigrationCheckpoint(ctx, stale, staleLease); !errors.Is(err, errLiveMigrationLeaseLost) {
		t.Fatalf("an old worker could load job state after takeover: %v", err)
	}
	continued := stored
	continued.Phase = liveMigrationContinued
	if err := third.saveLiveMigrationCheckpoint(ctx, running, fresh, liveMigrationCutover, continued); !errors.Is(err, errLiveMigrationLeaseLost) {
		t.Fatalf("the new worker could skip an unstored phase: %v", err)
	}
	fixture.readyError = errors.New("test source status was lost")
	must(third.execute(ctx, running, fresh))
	read()
	if state != "recovery_required" || stored.Phase != liveMigrationTransferQueued || code != liveMigrationResultUnconfirmed || fixture.fenced {
		t.Fatalf("uncertain source was not put into recoverable state: %s, %s, %s", state, code, stored.Phase)
	}
	if _, err := third.SubmitPower(ctx, actor, source, compute.NewID(), PowerRequest{VMID: move.Previous.VM.ID, Action: compute.PowerShutdown}, false); !errors.Is(err, ErrPowerBusy) {
		t.Fatalf("another VM operation bypassed the recovery reservation: %v", err)
	}
	must(third.ResumeLiveMigration(ctx, actor, job.ID))
	// The application checkpoint has not yet recorded cutover, but quorum
	// committed it before the user requested cancellation.
	fixture.phase = liveMigrationCutover
	must(third.CancelLiveMigration(ctx, actor, job.ID))
	fixture.readyError = nil
	fixture.ready = true
	fourth := worker()
	resumed, lastLease := claim(fourth)
	must(fourth.execute(ctx, resumed, lastLease))
	read()
	if state != "completed" || stored.Phase != LiveMigrationCompleted || stored.DestinationClaim != fixture.claim ||
		fixture.connections != 1 || fixture.fences != 1 || fixture.activations != 1 || sessions-sessionsBeforeMigration != 3 {
		t.Fatalf("migration did not resume and finish once: %s, %s, connections=%d, fences=%d, activations=%d, workers=%d",
			state, stored.Phase, fixture.connections, fixture.fences, fixture.activations, sessions)
	}
	var rejectedCount int
	must(db.QueryRow(ctx, `SELECT count(*) FROM job_events WHERE job_id=$1 AND status='cancel_rejected' AND detail=$2`, job.ID, liveMigrationCancelCutover).Scan(&rejectedCount))
	if rejectedCount != 1 || fixture.confirmedSourceCancel != 2 || fixture.confirmedTargetDiscard != 2 {
		t.Fatal("late cancellation touched a host or did not record the rejection")
	}
	if err := fourth.CancelLiveMigration(ctx, actor, job.ID); !errors.Is(err, ErrLiveMigrationCancelCutover) {
		t.Fatalf("accepted another cancellation after cutover: %v", err)
	}
	serialized, err := json.Marshal(stored)
	must(err)
	if strings.Contains(string(serialized), fixture.admission) {
		t.Fatal("PostgreSQL stored the direct peer admission secret")
	}
	t.Run("first ownership registration survives a lost host response", func(t *testing.T) {
		request := VMOwnershipRegistrationRequest{VMID: compute.NewID(), Revision: strings.Repeat("a", 64)}
		owned := cluster.Claim{VM: cluster.VM{ClusterID: move.Previous.VM.ClusterID, ID: request.VMID},
			Owner: move.Previous.Owner, Generation: 1}
		_, err := db.Exec(ctx, `INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at)
			VALUES ($1,'vm',$2,$3,now())`, source, request.VMID, agent.Resource{Kind: "vm", ExternalID: request.VMID,
			Status: "stopped", ConfigurationRevision: request.Revision, SystemDiskZFSPoolGUID: "1"})
		must(err)
		fail := true
		operation := compute.NewID()
		registration := New(db, nil, nil, nil, nil, nil, nil, nil, NativeWorkerOperations{
			RegisterVMOwner: func(_ context.Context, organization, host, id string, input VMOwnershipRegistrationRequest) (cluster.Claim, error) {
				if organization != org || host != source || id != operation || input != request {
					t.Fatal("the worker lost the job, reviewed host or VM revision")
				}
				if fail {
					return cluster.Claim{}, errors.New("host reply lost")
				}
				return owned, nil
			},
		})
		job, err := registration.SubmitVMOwnershipRegistration(ctx, actor, source, operation, request)
		must(err)
		run := func() {
			t.Helper()
			current, lease, err := registration.claim(ctx, RegisterVMOwner)
			must(err)
			if current.ID != job.ID {
				t.Fatal("the worker claimed another registration")
			}
			must(registration.execute(ctx, current, lease))
			_, err = db.Exec(ctx, `UPDATE jobs SET available_at=clock_timestamp() WHERE id=$1`, job.ID)
			must(err)
		}
		for i := 0; i < maxAttempts; i++ {
			run()
		}
		var status, code string
		must(db.QueryRow(ctx, `SELECT status,error_code FROM jobs WHERE id=$1`, job.ID).Scan(&status, &code))
		if status != "recovery_required" || code != vmOwnershipRegistrationUnconfirmed {
			t.Fatalf("the lost response was not recoverable: %s %s", status, code)
		}
		if _, err := registration.SubmitPower(ctx, actor, source, compute.NewID(), PowerRequest{VMID: request.VMID, Action: compute.PowerStart}, false); !errors.Is(err, ErrPowerBusy) {
			t.Fatalf("power bypassed the registration awaiting recovery: %v", err)
		}
		must(registration.ResumeVMOwnershipRegistration(ctx, actor, job.ID))
		fail = false
		run()
		var result cluster.Claim
		must(db.QueryRow(ctx, `SELECT status,result FROM jobs WHERE id=$1`, job.ID).Scan(&status, &result))
		if status != "completed" || result != owned {
			t.Fatalf("the same registration did not finish: %s %+v", status, result)
		}
	})
	t.Run("host evacuation waits for each child and verifies the drained host", func(t *testing.T) {
		two := [2]EvacuationVM{
			{ID: compute.NewID(), Name: "Alpha", Revision: originalRequest.Preparation.DefinitionRevision, Destinations: []string{destination}},
			{ID: compute.NewID(), Name: "Beta", Revision: originalRequest.Preparation.DefinitionRevision, Destinations: []string{destination}},
		}
		for _, guest := range two {
			_, err := db.Exec(ctx, `INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at)
				VALUES ($1,'vm',$2,$3,now())`, source, guest.ID, agent.Resource{Kind: "vm", ExternalID: guest.ID,
				Status: "running", ConfigurationRevision: guest.Revision})
			must(err)
		}
		_, err := db.Exec(ctx, `INSERT INTO role_assignments (user_id,role_id,scope_kind,scope_id)
			VALUES ($1,'cluster-admin','organization',$2)`, actor.ID, org)
		must(err)
		var placed cluster.HostPlacement
		var inspections []string
		var children []string
		remaining := []EvacuationBlocker{{Name: "Pinned container", Code: "evacuation_container_active"}}
		operations := HostEvacuationOperations{
			Placement: func(_ context.Context, organization, host string, change *cluster.HostPlacementChange) (cluster.HostPlacement, error) {
				if organization != org || host != source {
					t.Fatal("mis-scoped placement")
				}
				if change != nil {
					if placed.Revision != change.Revision || !change.Paused {
						t.Fatal("invalid placement change")
					}
					placed = cluster.HostPlacement{Paused: true, Revision: change.ID}
				}
				return placed, nil
			},
			Inspect: func(_ context.Context, organization, host, vm, target, operation string) (LiveMigrationRequest, string, error) {
				if !placed.Paused || organization != org || host != source || target != destination {
					t.Fatal("inspection started before placement pause or outside the plan")
				}
				inspections = append(inspections, vm)
				children = append(children, operation)
				checked := originalRequest
				checked.Preparation.Handoff.ID = operation
				checked.Preparation.Handoff.Previous.VM.ID = vm
				return checked, "", nil
			},
			Remaining: func(_ context.Context, organization, host string) ([]EvacuationBlocker, error) {
				if organization != org || host != source {
					t.Fatal("mis-scoped final check")
				}
				return remaining, nil
			},
		}
		service := func() *Service {
			return New(db, nil, nil, nil, nil, nil, nil, nil, NativeWorkerOperations{
				HostEvacuation: operations, LiveMigration: first.liveMigration,
			})
		}
		input := HostEvacuationRequest{HostEvacuationSubmission: HostEvacuationSubmission{
			ID: compute.NewID(), PreviewRevision: strings.Repeat("d", 64),
		}, VMs: two[:]}
		evacuation, err := service().SubmitHostEvacuation(ctx, actor, source, input)
		must(err)
		if duplicate, err := service().ReplayHostEvacuation(ctx, actor, source, input.HostEvacuationSubmission); err != nil || duplicate.ID != evacuation.ID {
			t.Fatalf("replayed evacuation = %s, %v", duplicate.ID, err)
		}
		concurrent := input
		concurrent.ID = compute.NewID()
		if _, err := service().SubmitHostEvacuation(ctx, actor, source, concurrent); !errors.Is(err, ErrEvacuationActive) {
			t.Fatalf("concurrent evacuation was accepted: %v", err)
		}
		if err := service().ResumeHostPlacement(ctx, org, source, func(string) error {
			t.Fatal("placement resumed during evacuation")
			return nil
		}); !errors.Is(err, ErrEvacuationActive) {
			t.Fatalf("resume did not return the active evacuation conflict: %v", err)
		}
		tick := func() {
			t.Helper()
			_, err := db.Exec(ctx, `UPDATE jobs SET available_at=clock_timestamp() WHERE id=$1`, evacuation.ID)
			must(err)
			// Each step starts with a new worker instance and only durable state.
			worker := service()
			parent, lease, err := worker.claim(ctx, EvacuateHost)
			must(err)
			if parent.ID != evacuation.ID {
				t.Fatal("claimed the wrong evacuation")
			}
			must(worker.execute(ctx, parent, lease))
		}
		tick() // pause and persist its revision
		tick() // queue Alpha and persist the child reference
		tick() // wait for Alpha
		if len(children) != 1 || inspections[0] != two[0].ID {
			t.Fatalf("inspection ran out of order: %v", inspections)
		}
		firstChild := children[0]
		_, err = db.Exec(ctx, "UPDATE jobs SET status='completed' WHERE id=$1", firstChild)
		must(err)
		tick() // persist Alpha's completion
		tick() // queue Beta
		if len(children) != 2 || inspections[1] != two[1].ID || children[1] == firstChild {
			t.Fatalf("did not queue exactly one second migration: %v", inspections)
		}
		_, err = db.Exec(ctx, "UPDATE jobs SET status='completed' WHERE id=$1", children[1])
		must(err)
		_, err = service().SubmitPower(ctx, actor, source, compute.NewID(), PowerRequest{VMID: two[0].ID, Action: compute.PowerStart}, false)
		must(err)
		tick()
		tick() // final check has a pinned container and a pre-existing guest operation
		finished, err := service().Get(ctx, org, evacuation.ID)
		must(err)
		var progress evacuationProgress
		must(json.Unmarshal(finished.Result, &progress))
		if finished.Status != "failed" || finished.ErrorCode != "evacuation_workloads_remaining" ||
			len(progress.Moves) != 2 || len(progress.Blockers) != 2 || progress.Blockers[1].Code != "evacuation_guest_jobs_pending" || !placed.Paused {
			t.Fatalf("reported an unsafe all-clear: %s %s %+v", finished.Status, finished.ErrorCode, progress)
		}
		must(service().ResumeHostPlacement(ctx, org, source, func(node string) error {
			if node != move.Previous.Owner.NodeID {
				t.Fatalf("resume resolved an unexpected node %s", node)
			}
			return nil
		}))
	})
}

type rejectedLiveMigrationReservation struct {
	liveMigrationQuorum
	err error
}

func (failure rejectedLiveMigrationReservation) ReserveLiveMigration(context.Context, cluster.Handoff) error {
	return failure.err
}

func TestLiveMigrationFlowDoesNotPollTerminalTransferFailure(t *testing.T) {
	if liveMigrationWaitsForSource(agent.VMError{Code: "live_migration_transfer_failed"}) {
		t.Fatal("terminal transfer failure was treated as a normal readiness wait")
	}
}
