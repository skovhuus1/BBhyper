package jobs

import (
	"context"
	"crypto/ed25519"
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
	"golang.org/x/crypto/ssh"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
)

func TestAddressPoolQueue(t *testing.T) {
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
	insert := func(query string, args ...any) string {
		t.Helper()
		var id string
		must(db.QueryRow(ctx, query, args...).Scan(&id))
		return id
	}
	newHost := func(org string) string {
		t.Helper()
		site := insert(`INSERT INTO datacenters (organization_id,name) VALUES ($1,$2) RETURNING id::text`, org, compute.NewID())
		return insert(`INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,
			hostname,version,kernel,capabilities,status,last_attempt,last_contact)
			VALUES ($1,$2,gen_random_uuid(),'Import host',$3,'fixture','1','6.12',
			'{"vmDiskImport":true,"vmPackageImport":true,"vmExportImport":true,"vmCloudInit":true,"portGroups":[{"vlan":202,"name":"Lab"}]}','reachable',now(),now()) RETURNING id::text`,
			org, site, "https://"+compute.NewID()+".invalid")
	}
	org := insert(`INSERT INTO organizations (name) VALUES ('managed export lab') RETURNING id::text`)
	other := insert(`INSERT INTO organizations (name) VALUES ('another export lab') RETURNING id::text`)
	host := newHost(org)
	actor := auth.User{OrganizationID: org, Permissions: []string{"vms.create", IPPermission}}
	actor.ID = insert(`INSERT INTO users (organization_id,email,password_hash) VALUES ($1,$2,'test') RETURNING id::text`,
		org, compute.NewID()+"@example.org")

	service := &Service{db: db}
	pool := AddressPool{VLAN: 202, Subnet: "192.0.2.0/24", First: "192.0.2.10", Last: "192.0.2.60", DNS: "192.0.2.1", Gateway: "192.0.2.1"}
	for _, bad := range []string{"192.0.2.0", "192.0.2.1", "192.0.2.99", "192.0.3.8", "::1"} {
		p := pool
		p.First = bad
		if p.valid() {
			t.Fatal("invalid start accepted", bad)
		}
	}
	create := AddressChange{Action: "create", Pool: pool}
	creator := actor
	creator.Permissions = []string{"vms.create"}
	if err := service.ChangeAddresses(ctx, creator, create); !errors.Is(err, ErrIPPermission) {
		t.Fatal(err)
	}
	must(service.ChangeAddresses(ctx, actor, create))
	create.Pool.First = "192.0.2.60"
	create.Pool.Last = "192.0.2.80"
	if err := service.ChangeAddresses(ctx, actor, create); !errors.Is(err, ErrIPConflict) {
		t.Fatal("overlap", err)
	}
	plan, err := service.AddressPlan(ctx, actor)
	must(err)
	if len(plan.Pools) != 1 || plan.Pools[0].Subnet != pool.Subnet {
		t.Fatal(plan)
	}
	foreign := actor
	foreign.OrganizationID = other
	hidden, err := service.AddressPlan(ctx, foreign)
	must(err)
	if len(hidden.Pools) != 0 {
		t.Fatal("cross-organization read")
	}
	reserve := AddressChange{Action: "reserve", ID: plan.Pools[0].ID, Host: host, Address: "192.0.2.20", Guest: "Cloud"}
	if err := service.ChangeAddresses(ctx, foreign, reserve); !errors.Is(err, ErrIPConflict) {
		t.Fatal("cross-organization write", err)
	}
	observed := insert(`INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at) VALUES($1,'vm','fixture',
 '{"networkVlan":202,"networkObservedIps":["192.0.2.19"],"additionalNetworkAdapters":[{"vlan":202,"observedIps":["192.0.2.20"]}]}',now()) RETURNING id::text`, newHost(org))
	for _, ip := range []string{"192.0.2.19", "192.0.2.20"} {
		duplicate := reserve
		duplicate.Address = ip
		if err := service.ChangeAddresses(ctx, actor, duplicate); !errors.Is(err, ErrIPObserved) {
			t.Fatal("observed address", ip, err)
		}
	}
	_, err = db.Exec(ctx, `UPDATE host_resources SET present=false WHERE id=$1`, observed)
	must(err)
	race := make(chan error, 2)
	for range 2 {
		go func() { race <- service.ChangeAddresses(ctx, actor, reserve) }()
	}
	a, b := <-race, <-race
	if !((a == nil && errors.Is(b, ErrIPConflict)) || (b == nil && errors.Is(a, ErrIPConflict))) {
		t.Fatalf("race: %v %v", a, b)
	}
	pub, _, err := ed25519.GenerateKey(nil)
	must(err)
	key, err := ssh.NewPublicKey(pub)
	must(err)
	spec := compute.VMImportSpec{Name: "Cloud", VCPUs: 2, MemoryMiB: 2048, DiskBus: compute.DiskBusVirtIO, NetworkVLAN: 202,
		Source:    compute.DiskImportSource{Name: "fresh.qcow2", Revision: strings.Repeat("a", 64), VirtualBytes: 4 << 30},
		CloudInit: compute.CloudInit{Hostname: "cloudtest", Username: "testuser", SSHKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))), Address: "192.0.2.20/24", DNS: pool.DNS, Gateway: pool.Gateway}}
	id := compute.NewID()
	// A later test claims the next available import across organizations.
	defer func() {
		_, err := db.Exec(ctx, "UPDATE jobs SET status='failed',finished_at=now() WHERE organization_id=$1 AND status='queued'", org)
		if err != nil {
			t.Error(err)
		}
	}()
	if _, err := service.SubmitVMImport(ctx, creator, host, id, spec); !errors.Is(err, ErrIPPermission) {
		t.Fatal("unauthorized", err)
	}
	bad := spec
	bad.Name = "Other"
	if _, err := service.SubmitVMImport(ctx, actor, host, id, bad); !errors.Is(err, ErrIPConflict) {
		t.Fatal("wrong name", err)
	}
	for range 2 {
		queued, err := service.SubmitVMImport(ctx, actor, host, id, spec)
		must(err)
		var saved compute.VMImportSpec
		must(json.Unmarshal(queued.Request, &saved))
		if saved.CloudInit != spec.CloudInit || saved.NetworkVLAN != pool.VLAN {
			t.Fatal("address changed in queue")
		}
		if output := os.Getenv("BBHYPER_TEST_ADDRESS_OUTPUT"); output != "" {
			// Only export the public guest configuration of this synthetic test.
			data, err := json.Marshal(saved.CloudInit)
			must(err)
			must(os.WriteFile(output, data, 0600))
		}
	}
	if _, err := service.SubmitVMImport(ctx, actor, host, compute.NewID(), spec); !errors.Is(err, ErrIPConflict) {
		t.Fatal("duplicate assignment", err)
	}
	plan, err = service.AddressPlan(ctx, actor)
	must(err)
	if len(plan.Reservations) != 1 || plan.Reservations[0].VM != id {
		t.Fatal(plan)
	}
	if err := service.ChangeAddresses(ctx, actor, AddressChange{Action: "release", ID: plan.Reservations[0].ID}); !errors.Is(err, ErrIPConflict) {
		t.Fatal("released active address", err)
	}

	_, err = db.Exec(ctx, "UPDATE jobs SET status='completed',finished_at=now() WHERE id=$1", id)
	must(err)
	must(pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return completeVMDeletion(ctx, tx, Job{OrganizationID: org, HostID: host}, agent.VMDeleteResult{ID: id})
	}))
	release := AddressChange{Action: "release", ID: plan.Reservations[0].ID}
	must(service.ChangeAddresses(ctx, actor, release))
	must(service.ChangeAddresses(ctx, actor, reserve))
	second := compute.NewID()
	_, err = service.SubmitVMImport(ctx, actor, host, second, spec)
	must(err)
	_, err = db.Exec(ctx, "UPDATE jobs SET status='failed',finished_at=now() WHERE id=$1", second)
	must(err)
	plan, err = service.AddressPlan(ctx, actor)
	must(err)
	release.ID = plan.Reservations[0].ID
	if err := service.ChangeAddresses(ctx, actor, release); !errors.Is(err, ErrIPConflict) {
		t.Fatal("released before inventory refresh", err)
	}
	_, err = db.Exec(ctx, "UPDATE host_connections SET last_contact=clock_timestamp() WHERE id=$1", host)
	must(err)
	must(service.ChangeAddresses(ctx, actor, release))
	must(service.ChangeAddresses(ctx, actor, AddressChange{Action: "remove", ID: reserve.ID}))
}
