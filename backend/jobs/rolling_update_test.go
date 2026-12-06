package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"slices"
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
	"virtualization-platform/update-engine"
)

func TestRollingUpdatePersistsSerialExecution(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_UPDATE_DB")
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
	schema := "bbh_rolling_" + strings.ReplaceAll(compute.NewID(), "-", "")
	identifier := pgx.Identifier{schema}.Sanitize()
	_, err = admin.Exec(ctx, "CREATE SCHEMA "+identifier)
	must(err)
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		if _, err := admin.Exec(cleanup, "DROP SCHEMA "+identifier+" CASCADE"); err != nil {
			t.Errorf("remove rolling update test schema: %v", err)
		}
	}()
	isolated := config.Copy()
	isolated.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(ctx, isolated)
	must(err)
	defer db.Close()
	must(migrations.Apply(ctx, db, slog.New(slog.NewTextHandler(io.Discard, nil))))

	for _, stop := range []bool{false, true} {
		name := "both hosts complete"
		if stop {
			name = "failed health blocks second host"
		}
		t.Run(name, func(t *testing.T) {
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			exec := func(statement string, args ...any) {
				t.Helper()
				if _, err := db.Exec(ctx, statement, args...); err != nil {
					t.Fatal(err)
				}
			}
			id := func(statement string, args ...any) string {
				t.Helper()
				var value string
				if err := db.QueryRow(ctx, statement, args...).Scan(&value); err != nil {
					t.Fatal(err)
				}
				return value
			}
			org := id("INSERT INTO organizations (name) VALUES ($1) RETURNING id::text", name)
			actor := auth.User{OrganizationID: org,
				ID: id("INSERT INTO users (organization_id,email,password_hash) VALUES ($1,$2,'fixture') RETURNING id::text", org, org+"@example.test")}
			exec(`INSERT INTO role_assignments (user_id,role_id,scope_kind,scope_id)
				VALUES ($1,'super-admin','organization',$2)`, actor.ID, org)
			location := id("INSERT INTO datacenters (organization_id,name) VALUES ($1,'Lab') RETURNING id::text", org)
			plan := RollingUpdatePlan{ClusterID: id(`INSERT INTO host_clusters (organization_id,datacenter_id,name)
				VALUES ($1,$2,'Cluster') RETURNING id::text`, org, location),
				Cluster: "Cluster", ManifestID: strings.Repeat("a", 64), Channel: "stable"}
			boots := map[string]string{}
			observations := map[string]update.BootNodeObservation{}
			for index, name := range []string{"First", "Second"} {
				node := compute.NewID()
				observation := update.ObserveBootNode(nil)
				bootID := compute.NewID()
				host := id(`INSERT INTO host_connections (organization_id,datacenter_id,cluster_id,agent_id,name,endpoint,
					hostname,version,kernel,capabilities,status,last_attempt,last_contact,boot_update,boot_update_seen_at)
					VALUES ($1,$2,$3,$4,$5,'https://'||$5||'.fixture.invalid',$5,'1.0.0','6.12',
						$6,'reachable',now(),now(),$7,now()) RETURNING id::text`, org, location, plan.ClusterID, node, name,
					agent.Capabilities{BootUpdates: true, BootReboot: true, HostRestartBootID: bootID}, observation)
				planID := strings.Repeat(string(rune('b'+index)), 64)
				prepared := update.NodePreview{PlanID: planID, ManifestID: plan.ManifestID, Channel: plan.Channel,
					InstalledVersion: "1.0.0", Version: "1.1.0", Add: 1, Prepared: true, ReviewConfig: []string{}}
				preparation := id(`INSERT INTO jobs (id,organization_id,actor_id,host_id,kind,request,result,status,finished_at)
					VALUES (gen_random_uuid(),$1,$2,$3,$4,'{}',$5,'completed',now()) RETURNING id::text`, org, actor.ID, host, PrepareUpdate, prepared)
				plan.Hosts = append(plan.Hosts, RollingUpdateHost{ID: host, Name: name, NodeID: node, Version: "1.0.0",
					TargetVersion: "1.1.0", PreparationID: preparation, PlanID: planID})
				plan.Members = append(plan.Members, host)
				observations[host], boots[host] = observation, bootID
			}
			slices.Sort(plan.Members)
			first, second := plan.Hosts[0].ID, plan.Hosts[1].ID
			guestID := compute.NewID()
			placements := map[string]cluster.HostPlacement{}
			var rebooted, resumed []string
			reads := map[string]int{}
			guestDrained, lostPause := false, false
			options := NativeWorkerOperations{
				LiveMigration: func(context.Context, string, string, string, LiveMigrationRequest) (LiveMigrationFlow, func(), error) {
					t.Fatal("the test only acts on the evacuation job's durable result")
					return LiveMigrationFlow{}, nil, nil
				},
				HostEvacuation: HostEvacuationOperations{Placement: func(_ context.Context, organization, host string,
					change *cluster.HostPlacementChange,
				) (cluster.HostPlacement, error) {
					if organization != org || (host == second && !slices.Contains(resumed, first)) {
						t.Fatal("placement changed outside the approved cluster order")
					}
					previous := placements[host]
					if change == nil || (previous.Revision == change.ID && previous.Paused == change.Paused) {
						return previous, nil
					}
					if previous.Revision != change.Revision || previous.Paused == change.Paused {
						t.Fatalf("unexpected placement transition: %+v from %+v", change, previous)
					}
					placements[host] = cluster.HostPlacement{Revision: change.ID, Paused: change.Paused}
					if !change.Paused {
						resumed = append(resumed, host)
					} else if !lostPause {
						lostPause = true
						return cluster.HostPlacement{}, context.DeadlineExceeded
					}
					return placements[host], nil
				}},
				RollingUpdate: RollingUpdateOperations{
					Inspect: func(_ context.Context, organization string, approved RollingUpdatePlan, host RollingUpdateHost,
						pauseID, reservationID string,
					) (RollingHostInspection, error) {
						if organization != org || approved.Revision() != plan.Revision() ||
							(host.ID == second && !slices.Contains(resumed, first)) ||
							(pauseID != "" && placements[host.ID] != (cluster.HostPlacement{Paused: true, Revision: pauseID})) {
							t.Fatal("inspection lost the approved scope or placement")
						}
						current := observations[host.ID]
						if reservationID != "" && (current.Update == nil || current.Update.OperationID != reservationID) {
							t.Fatal("reboot did not hold the exact reservation")
						}
						view := RollingHostInspection{Boot: current, EvacuationRevision: strings.Repeat("d", 64)}
						if host.ID == first && !guestDrained {
							view.Workloads = []EvacuationVM{{ID: guestID, Name: "Guest", Revision: strings.Repeat("e", 64),
								Destinations: []string{second}}}
						}
						return view, nil
					},
					Health: func(_ context.Context, organization string, target BootUpdateHealthTarget) RollingHealth {
						if organization != org || !target.Clustered || target.Baseline == nil ||
							target.Baseline.BootID != boots[target.HostID] || target.Prepared == nil ||
							target.Prepared.ManifestID != plan.ManifestID || !placements[target.HostID].Paused {
							t.Fatal("health verification lost the reboot evidence or maintenance state")
						}
						reads[target.HostID]++
						if reads[target.HostID] == 1 {
							return RollingHealth{State: "waiting"}
						}
						if stop {
							return RollingHealth{State: "needs_attention",
								Checks: []RollingUpdateCheck{{ID: "services", Code: "update_health_services_unready"}}}
						}
						return RollingHealth{State: "ready"}
					},
				},
				ControlBootUpdate: func(_ context.Context, organization, host string, command update.BootNodeCommand) (update.BootNodeUpdate, error) {
					current := observations[host]
					if organization != org || !placements[host].Paused || !guestDrained || command.Revision != current.Revision ||
						(host == second && !slices.Contains(resumed, first)) {
						t.Fatal("boot control started outside the approved sequence")
					}
					receipt := update.BootNodeUpdate{PlanID: command.PlanID, Channel: plan.Channel, Version: "1.1.0",
						State: "scheduled", OperationID: command.OperationID, ScheduledBoot: boots[host]}
					if command.Action == "reboot" {
						rebooted = append(rebooted, host)
						receipt.State = "rebooting"
					}
					observations[host] = update.ObserveBootNode(&receipt)
					exec("UPDATE host_connections SET boot_update=$2, boot_update_seen_at=now() WHERE id=$1", host, observations[host])
					return receipt, nil
				},
			}
			service := func() *Service { return New(db, nil, nil, nil, nil, nil, nil, nil, options) }
			input := RollingUpdateRequest{Plan: plan, Approval: RollingUpdateApproval{ID: compute.NewID(),
				ClusterID: plan.ClusterID, ManifestID: plan.ManifestID, Channel: plan.Channel, Revision: plan.Revision()}}
			if _, err := service().SubmitRollingUpdate(ctx, actor, input); !errors.Is(err, ErrInvalid) {
				t.Fatalf("accepted approval without reboots: %v", err)
			}
			input.Approval.ApproveReboots = true
			job, err := service().SubmitRollingUpdate(ctx, actor, input)
			must(err)
			replay, err := service().ReplayRollingUpdate(ctx, actor, input.Approval)
			must(err)
			if replay.ID != job.ID {
				t.Fatal("approval replay changed the operation")
			}
			conflict := input
			conflict.Approval.ID = compute.NewID()
			if _, err := service().SubmitRollingUpdate(ctx, actor, conflict); !errors.Is(err, ErrRollingUpdateActive) {
				t.Fatalf("accepted overlapping cluster update: %v", err)
			}
			if _, err := service().SubmitHostRestart(ctx, actor, second, update.HostRestartCommand{
				OperationID: compute.NewID(), BootID: boots[second],
			}); !errors.Is(err, ErrRollingUpdateActive) {
				t.Fatalf("a manual restart bypassed the rollout: %v", err)
			}
			tick := func(kind, expected string) {
				t.Helper()
				worker := service()
				pulled, lease, err := worker.claim(ctx, kind)
				if err != nil || pulled.ID != expected {
					t.Fatalf("claim %s %s: got %s, %v", kind, expected, pulled.ID, err)
				}
				must(worker.execute(ctx, pulled, lease))
			}
			var detail Detail
			for i := 0; i < 28; i++ {
				exec("UPDATE jobs SET available_at=now() WHERE id=$1", job.ID)
				tick(RollingUpdate, job.ID)
				detail, err = service().Get(ctx, org, job.ID)
				must(err)
				if !clusterChildPending(detail.Job) {
					break
				}
				var progress rollingUpdateResult
				must(json.Unmarshal(detail.Result, &progress))
				step := progress.Hosts[len(progress.Hosts)-1]
				if step.EvacuationJobID != "" && !guestDrained {
					// Observe one whole waiting turn before the evacuation finishes.
					if i < 4 {
						continue
					}
					if step.ScheduleJobID != "" {
						t.Fatal("an update was scheduled before evacuation finished")
					}
					exec("UPDATE jobs SET status='completed',finished_at=now() WHERE id=$1", step.EvacuationJobID)
					guestDrained = true
				}
				for _, childID := range []string{step.ScheduleJobID, step.RebootJobID} {
					if childID != "" && id("SELECT status FROM jobs WHERE id=$1", childID) == "queued" {
						tick(BootUpdate, childID)
					}
				}
			}
			if stop {
				if detail.Status != "failed" || detail.ErrorCode != "rolling_update_health_failed" ||
					!slices.Equal(rebooted, []string{first}) || len(resumed) != 0 || !placements[first].Paused || placements[second].Paused {
					t.Fatalf("failed health did not stop the rollout: %+v rebooted %v resumed %v", detail.Job, rebooted, resumed)
				}
			} else if detail.Status != "completed" || !slices.Equal(rebooted, []string{first, second}) ||
				!slices.Equal(resumed, rebooted) || !lostPause {
				t.Fatalf("rollout did not complete and resume in order: %+v rebooted %v resumed %v", detail.Job, rebooted, resumed)
			}
		})
	}
}
