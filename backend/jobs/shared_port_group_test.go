package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/secrets"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
	"virtualization-platform/network-engine"
)

func TestSharedPortGroupPlan(t *testing.T) {
	first, second := compute.NewID(), compute.NewID()
	ids := []string{first, second}
	slices.Sort(ids)
	group := network.PortGroup{VLAN: 204, Name: "Shared lab"}
	proposal := agent.PortGroupPlan{PortGroup: group, Switch: network.Switch, Shared: true}
	plan := SharedPortGroupPlan{ClusterID: compute.NewID(), VLAN: group.VLAN, Name: group.Name,
		Hosts: []SharedPortGroupHost{{HostID: ids[0], Plan: proposal}, {HostID: ids[1], Plan: proposal}}}
	if !plan.valid() {
		t.Fatal("valid shared port group rejected")
	}
	for _, invalid := range []SharedPortGroupPlan{
		{ClusterID: plan.ClusterID, VLAN: 204, Name: group.Name, Hosts: plan.Hosts[:1]},
		{ClusterID: plan.ClusterID, VLAN: 205, Name: group.Name, Hosts: plan.Hosts},
		{ClusterID: plan.ClusterID, VLAN: 204, Name: "A different group", Hosts: plan.Hosts},
		{ClusterID: plan.ClusterID, VLAN: 204, Name: group.Name, Hosts: []SharedPortGroupHost{plan.Hosts[0], plan.Hosts[0]}},
	} {
		if invalid.valid() {
			t.Errorf("invalid shared port group accepted: %+v", invalid)
		}
	}
}

func TestSharedPortGroupQueue(t *testing.T) {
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
	id := func(sql string, args ...any) string {
		t.Helper()
		var id string
		must(db.QueryRow(ctx, sql, args...).Scan(&id))
		return id
	}
	org := id("INSERT INTO organizations (name) VALUES ('shared network lab') RETURNING id::text")
	actor := auth.User{OrganizationID: org, ID: id("INSERT INTO users (organization_id,email,password_hash) VALUES ($1,'shared-network@example.org','test') RETURNING id::text", org)}
	otherUser := auth.User{OrganizationID: org, ID: id("INSERT INTO users (organization_id,email,password_hash) VALUES ($1,'other-network@example.org','test') RETURNING id::text", org)}
	site := id("INSERT INTO datacenters (organization_id,name) VALUES ($1,'network lab') RETURNING id::text", org)
	cluster := id("INSERT INTO host_clusters (organization_id,datacenter_id,name) VALUES ($1,$2,'A') RETURNING id::text", org, site)
	otherCluster := id("INSERT INTO host_clusters (organization_id,datacenter_id,name) VALUES ($1,$2,'B') RETURNING id::text", org, site)
	host := func(cluster, endpoint string) string {
		return id(`INSERT INTO host_connections (organization_id,datacenter_id,cluster_id,agent_id,name,endpoint,
			hostname,version,kernel,capabilities,status,last_attempt,last_contact)
			VALUES ($1,$2,$3,gen_random_uuid(),'Network host',$4,'fixture','1','6.12','{"sharedPortGroups":true}','reachable',now(),now()) RETURNING id::text`,
			org, site, cluster, endpoint)
	}
	first := host(cluster, "https://first.fixture.invalid")
	second := host(cluster, "https://second.fixture.invalid")
	outside := host(otherCluster, "https://outside.fixture.invalid")
	jobID := compute.NewID()
	group := network.PortGroup{VLAN: 204, Name: "Shared test VLAN"}
	proposal := func(_ context.Context, organization, hostID, operation string, change agent.PortGroupChange) (agent.PortGroupPlan, error) {
		if organization != org || operation != jobID || (hostID != first && hostID != second) || change.PortGroup != group || !change.Shared {
			t.Error("unexpected preview target or operation")
		}
		return agent.PortGroupPlan{PortGroup: group, Switch: network.Switch, Shared: true}, nil
	}
	vault, err := secrets.New(make([]byte, 32))
	must(err)
	unreachable := true
	service := &Service{db: db, vault: vault, applyPortGroup: func(_ context.Context, organization, hostID, operation string, plan agent.PortGroupPlan) (agent.PortGroupPlan, error) {
		if organization != org || operation != jobID || (hostID != first && hostID != second) || plan.PortGroup != group || !plan.Shared {
			t.Error("unexpected apply target or operation")
		}
		if unreachable && hostID == second {
			return agent.PortGroupPlan{}, context.DeadlineExceeded
		}
		return plan, nil
	}}
	if _, err := service.PreviewSharedPortGroup(ctx, actor, jobID, []string{first, outside}, group, proposal); !errors.Is(err, ErrSharedPortGroupScope) {
		t.Fatalf("cross-cluster preview: %v", err)
	}
	if _, err := service.PreviewSharedPortGroup(ctx, actor, jobID, []string{first, first}, group, proposal); !errors.Is(err, ErrInvalid) {
		t.Fatalf("duplicate host preview: %v", err)
	}
	preview, err := service.PreviewSharedPortGroup(ctx, actor, jobID, []string{second, first}, group, proposal)
	must(err)
	if _, err := service.SubmitSharedPortGroup(ctx, otherUser, jobID, preview.Token); !errors.Is(err, ErrSharedPortGroupPreview) {
		t.Fatalf("another user could reuse the preview: %v", err)
	}
	job, err := service.SubmitSharedPortGroup(ctx, actor, jobID, preview.Token)
	must(err)
	replay, err := service.SubmitSharedPortGroup(ctx, actor, jobID, preview.Token)
	must(err)
	if job.ID != jobID || job.Kind != CreateSharedPortGroup || replay.ID != job.ID {
		t.Fatalf("replayed preview changed the job: %+v", replay)
	}
	localID := compute.NewID()
	local, err := service.IssuePortGroupPreview(actor, second, localID, agent.PortGroupPlan{PortGroup: group, Switch: network.Switch})
	must(err)
	if _, err := service.SubmitPortGroup(ctx, actor, second, localID, local); !errors.Is(err, ErrSharedPortGroupBusy) {
		t.Fatalf("racing local job was not blocked: %v", err)
	}
	_, err = db.Exec(ctx, "UPDATE jobs SET attempts=$2 WHERE id=$1", jobID, maxAttempts-1)
	must(err)
	run := func() (Detail, sharedPortGroupResult) {
		t.Helper()
		claimed, lease, err := service.claim(ctx, CreateSharedPortGroup)
		must(err)
		must(service.execute(ctx, claimed, lease))
		detail, err := service.Get(ctx, org, jobID)
		must(err)
		var result sharedPortGroupResult
		must(json.Unmarshal(detail.Result, &result))
		return detail, result
	}
	detail, result := run()
	if detail.Status != "recovery_required" || detail.ErrorCode != sharedPortGroupUnconfirmed ||
		result.Generation != network.GroupRevision(jobID) || len(result.Hosts) != 2 {
		t.Fatalf("partial application was not recorded: %+v %+v", detail.Job, result)
	}
	for _, status := range result.Hosts {
		if status.Confirmed != (status.HostID == first) {
			t.Fatalf("unexpected host confirmation: %+v", status)
		}
	}
	unreachable = false
	must(service.ResumeSharedPortGroup(ctx, actor, jobID))
	detail, result = run()
	if detail.Status != "completed" || len(result.Hosts) != 2 || !result.Hosts[0].Confirmed || !result.Hosts[1].Confirmed ||
		result.Generation != network.GroupRevision(jobID) {
		t.Fatalf("resume did not confirm both hosts with the original identity: %+v %+v", detail.Job, result)
	}
}
