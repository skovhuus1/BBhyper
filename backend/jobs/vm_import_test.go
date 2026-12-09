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
	"virtualization-platform/network-engine"
)

func TestVMImportExportQueue(t *testing.T) {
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
			'{"vmDiskImport":true,"vmPackageImport":true,"vmExportImport":true}','reachable',now(),now()) RETURNING id::text`,
			org, site, "https://"+compute.NewID()+".invalid")
	}
	org := insert(`INSERT INTO organizations (name) VALUES ('managed export lab') RETURNING id::text`)
	other := insert(`INSERT INTO organizations (name) VALUES ('another export lab') RETURNING id::text`)
	host, otherHost := newHost(org), newHost(org)
	actor := auth.User{OrganizationID: org, Permissions: []string{"vms.create", ExportVMPermission}}
	actor.ID = insert(`INSERT INTO users (organization_id,email,password_hash) VALUES ($1,$2,'test') RETURNING id::text`,
		org, compute.NewID()+"@example.org")
	creator := actor
	creator.Permissions = []string{"vms.create"}
	foreign := auth.User{OrganizationID: other, Permissions: actor.Permissions}
	export := compute.VMImportExport{ID: compute.NewID(),
		Artifact: compute.VMExportArtifact{Bytes: 12000, SHA256: strings.Repeat("a", 64)}}
	_, err = db.Exec(ctx, `INSERT INTO jobs (id,organization_id,actor_id,host_id,kind,request,status,result)
		VALUES ($1,$2,$3,$4,$5,'{}','completed',$6)`, export.ID, org, actor.ID, host, ExportVM, export.Artifact)
	must(err)
	service := &Service{db: db}
	if _, err := service.VMImportExport(ctx, creator, host, export.ID); !errors.Is(err, ErrVMImportExportPermission) {
		t.Fatalf("preview without export permission: %v", err)
	}
	wantCode := func(err error, code string) {
		t.Helper()
		var failure agent.VMError
		if !errors.As(err, &failure) || failure.Code != code {
			t.Fatalf("expected %s, got %v", code, err)
		}
	}
	_, err = service.VMImportExport(ctx, foreign, host, export.ID)
	wantCode(err, "vm_import_source")
	if source, err := service.VMImportExport(ctx, actor, host, export.ID); err != nil || source != export {
		t.Fatalf("preview of owned export: %+v, %v", source, err)
	}
	spec := compute.VMImportSpec{Name: "Restored VM", VCPUs: 1, MemoryMiB: 384, DiskBus: compute.DiskBusVirtIO,
		Source: compute.DiskImportSource{Name: export.ID + ".ova", VirtualBytes: 12 << 20, Revision: strings.Repeat("b", 64), Export: export}}
	id := compute.NewID()
	if _, err := service.SubmitVMImport(ctx, creator, host, id, spec); !errors.Is(err, ErrVMImportExportPermission) {
		t.Fatalf("import without export permission: %v", err)
	}
	_, err = service.SubmitVMImport(ctx, actor, otherHost, id, spec)
	wantCode(err, "vm_import_unavailable")
	t.Run("transfer binds the completed export host", func(t *testing.T) {
		foreignHost := newHost(other)
		_, err := service.VMImportExport(ctx, actor, foreignHost, export.ID)
		wantCode(err, "vm_import_source")
		_, err = db.Exec(ctx, `UPDATE host_connections SET capabilities=capabilities || '{"vmImportTransfer":true}' WHERE id=$1`, otherHost)
		must(err)
		source, err := service.VMImportExport(ctx, actor, otherHost, export.ID)
		want := export
		want.HostID = host
		if err != nil || source != want {
			t.Fatalf("cross-host preview identified the wrong source: %+v, %v", source, err)
		}
		remote := spec
		remote.Source.Export = source
		importID := compute.NewID()
		if _, err := service.SubmitVMImport(ctx, creator, otherHost, importID, remote); !errors.Is(err, ErrVMImportExportPermission) {
			t.Fatalf("cross-host import without export permission: %v", err)
		}
		remote.Source.Export.HostID = otherHost
		_, err = service.SubmitVMImport(ctx, actor, otherHost, importID, remote)
		wantCode(err, "vm_import_changed")
		remote.Source.Export = source
		if queued, err := service.SubmitVMImport(ctx, actor, otherHost, importID, remote); err != nil ||
			queued.Status != "queued" || queued.HostID != otherHost {
			t.Fatalf("cross-host import did not queue: %+v, %v", queued, err)
		}
		service.importVM = func(_ context.Context, organization, destination, jobID string, request compute.VMImportSpec) (compute.VMImportStatus, error) {
			if organization != org || destination != otherHost || jobID != importID || request.Source.Export != source {
				t.Fatal("management sent the job to a different source or destination")
			}
			return compute.VMImportStatus{State: "transferring"}, nil
		}
		claimed, lease, err := service.claim(ctx, ImportVM)
		must(err)
		must(service.execute(ctx, claimed, lease))
		detail, err := service.Get(ctx, org, importID)
		must(err)
		if detail.Status != "queued" || detail.Phase != vmImportTransfer {
			t.Fatalf("unexpected archive transfer phase: %+v", detail)
		}
	})
	forged := spec
	forged.Source.Export.Artifact.Bytes++
	_, err = service.SubmitVMImport(ctx, actor, host, id, forged)
	wantCode(err, "vm_import_changed")
	if queued, err := service.SubmitVMImport(ctx, actor, host, id, spec); err != nil || queued.ID != id || queued.Status != "queued" {
		t.Fatalf("import did not queue after rejected submissions: %+v, %v", queued, err)
	}
	_, err = db.Exec(ctx, `UPDATE host_connections SET capabilities=capabilities-'vmExportImport' WHERE id=$1`, host)
	must(err)
	_, err = service.SubmitVMImport(ctx, actor, host, compute.NewID(), spec)
	wantCode(err, "vm_import_unavailable")
	if replay, err := service.SubmitVMImport(ctx, actor, host, id, spec); err != nil || replay.ID != id {
		t.Fatalf("retry of accepted import: %+v, %v", replay, err)
	}
	_, err = db.Exec(ctx, `UPDATE jobs SET status='recovery_required' WHERE id=$1`, id)
	must(err)
	if err := service.ResumeVMImport(ctx, creator, id); !errors.Is(err, ErrVMImportExportPermission) {
		t.Fatalf("resume without export permission: %v", err)
	}
	must(service.ResumeVMImport(ctx, actor, id))

	t.Run("recovery requires permission and a compatible host", func(t *testing.T) {
		recovery := compute.VMImportSpec{Name: "Recovered VM", VCPUs: 1, MemoryMiB: 384, DiskBus: compute.DiskBusSATA,
			Source: compute.DiskImportSource{Name: "disk.qcow2", Revision: strings.Repeat("c", 64),
				VirtualBytes: 12 << 20, Recovery: compute.RecoverySystemDisk{VMID: compute.NewID()}}}
		recoveryID := compute.NewID()
		if _, err := service.SubmitVMImport(ctx, creator, host, recoveryID, recovery); !errors.Is(err, ErrVMRecoveryPermission) {
			t.Fatalf("recovery queued without restore permission: %v", err)
		}
		recoverer := creator
		recoverer.Permissions = []string{"vms.create", RestoreBackupPermission}
		_, err := service.SubmitVMImport(ctx, recoverer, host, recoveryID, recovery)
		wantCode(err, "vm_import_unavailable")
		_, err = db.Exec(ctx, "UPDATE host_connections SET capabilities=capabilities || '{\"recoveryDiskImport\":true}' WHERE id=$1", host)
		must(err)
		guestWithNetwork := recovery
		guestWithNetwork.NetworkVLAN = 20
		if _, err := service.SubmitVMImport(ctx, recoverer, host, recoveryID, guestWithNetwork); !errors.Is(err, ErrInvalid) {
			t.Fatalf("recovery accepted a connected network: %v", err)
		}
		queued, err := service.SubmitVMImport(ctx, recoverer, host, recoveryID, recovery)
		if err != nil || queued.ID != recoveryID || queued.HostID != host || queued.Status != "queued" {
			t.Fatalf("recovery job did not queue: %+v, %v", queued, err)
		}
		replay, err := service.SubmitVMImport(ctx, recoverer, host, recoveryID, recovery)
		if err != nil || replay.ID != queued.ID {
			t.Fatalf("recovery was not idempotent: %+v, %v", replay, err)
		}
		_, err = db.Exec(ctx, "UPDATE jobs SET status='recovery_required' WHERE id=$1", recoveryID)
		must(err)
		if err := service.ResumeVMImport(ctx, creator, recoveryID); !errors.Is(err, ErrVMRecoveryPermission) {
			t.Fatalf("resume without restore permission: %v", err)
		}
		must(service.ResumeVMImport(ctx, recoverer, recoveryID))
	})

	t.Run("XVA requires a compatible agent", func(t *testing.T) {
		xva := spec
		xva.Source.Export = compute.VMImportExport{}
		xva.Source.Name = "guest.xva.zst"
		importID := compute.NewID()
		_, err := service.SubmitVMImport(ctx, actor, host, importID, xva)
		wantCode(err, "vm_import_unavailable")
		_, err = db.Exec(ctx, `UPDATE host_connections SET capabilities=capabilities || '{"vmXvaImport":true}' WHERE id=$1`, host)
		must(err)
		if queued, err := service.SubmitVMImport(ctx, actor, host, importID, xva); err != nil || queued.Status != "queued" {
			t.Fatalf("XVA did not queue on a compatible agent: %+v, %v", queued, err)
		}
	})

	t.Run("OVA binds every selected port group", func(t *testing.T) {
		ova := spec
		ova.Source.Export = compute.VMImportExport{}
		must(json.Unmarshal([]byte(`[{"slot":2,"sourceNetwork":"Source lab","model":"e1000"},{"slot":7}]`),
			&ova.Source.Suggested.AdditionalNetworkAdapters))
		group := network.PortGroup{VLAN: 52, Name: "Destination lab", Generation: strings.Repeat("c", 64)}
		_, err := db.Exec(ctx, `UPDATE host_connections SET capabilities=jsonb_set(capabilities,'{portGroups}',$2::jsonb) WHERE id=$1`,
			host, []network.PortGroup{group})
		must(err)
		choose := func(generation string) {
			ova.AdditionalNetworks, err = network.NewVMNetworkMappings([]network.VMNetworkMapping{
				{Slot: 2, VLAN: group.VLAN, Generation: generation}, {Slot: 7},
			})
			must(err)
		}
		choose(group.Generation)
		id := compute.NewID()
		_, err = service.SubmitVMImport(ctx, actor, host, id, ova)
		wantCode(err, "vm_import_unavailable")
		_, err = db.Exec(ctx, `UPDATE host_connections SET capabilities=capabilities || '{"vmMultipleNetworkAdapters":true}' WHERE id=$1`, host)
		must(err)
		choose(strings.Repeat("e", 64))
		_, err = service.SubmitVMImport(ctx, actor, host, id, ova)
		wantCode(err, "port_group_plan_changed")
		choose(group.Generation)
		for range 2 {
			queued, err := service.SubmitVMImport(ctx, actor, host, id, ova)
			must(err)
			var request compute.VMImportSpec
			must(json.Unmarshal(queued.Request, &request))
			if queued.ID != id || request != ova {
				t.Fatalf("the queued import lost its destination mappings: %+v", request)
			}
		}
	})

	t.Run("modern guest CPU requires compatible disk import", func(t *testing.T) {
		windows := spec
		windows.ModernCPU = true
		windows.Source = compute.DiskImportSource{Name: "windows.qcow2", VirtualBytes: 64 << 30,
			Revision: strings.Repeat("d", 64)}
		importID := compute.NewID()
		_, err := db.Exec(ctx, `UPDATE host_connections SET capabilities=capabilities || '{"vmModernCPU":true}' WHERE id=$1`, host)
		must(err)
		_, err = service.SubmitVMImport(ctx, creator, host, importID, windows)
		wantCode(err, "vm_modern_cpu_unavailable")

		_, err = db.Exec(ctx, `UPDATE host_connections SET capabilities=capabilities || '{"vmImportModernCPU":true}' WHERE id=$1`, host)
		must(err)
		queued, err := service.SubmitVMImport(ctx, creator, host, importID, windows)
		must(err)
		var request compute.VMImportSpec
		must(json.Unmarshal(queued.Request, &request))
		if queued.ID != importID || request != windows || !request.Definition(importID).ModernCPU {
			t.Fatalf("the queued import lost its CPU setting: %+v", request)
		}
		_, err = db.Exec(ctx, `UPDATE host_connections SET capabilities=capabilities-'vmImportModernCPU' WHERE id=$1`, host)
		must(err)
		if replay, err := service.SubmitVMImport(ctx, creator, host, importID, windows); err != nil || replay.ID != importID {
			t.Fatalf("replay of an accepted Windows import: %+v, %v", replay, err)
		}
	})
}
