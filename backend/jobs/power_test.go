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
	"virtualization-platform/backend/media"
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
		VALUES ($1,$2,gen_random_uuid(),'Power host','https://fixture.invalid','fixture','1','6.12','{"vmPower":true,"vmEdit":true,"vmDelete":true}','reachable',now(),now()) RETURNING id::text`, org, site)
	vm := compute.NewID()
	resource := id(`INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at)
		VALUES ($1,'vm',$2,'{"status":"stopped","name":"Edited fixture"}',now()) RETURNING id::text`, host, vm)
	jobID := compute.NewID()
	change := PowerRequest{VMID: vm, Action: compute.PowerStart}
	service := &Service{db: db, powerVM: func(_ context.Context, organization, target, guest string, input agent.PowerInput, _ func(agent.ShutdownProgress)) (agent.VMResult, error) {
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
	// Scoped delegation is explicit. Revoke a grant between queueing and
	// dispatch and verify that no agent call can escape the revocation.
	delegated := compute.NewID()
	_, err = db.Exec(ctx, `INSERT INTO role_assignments(user_id,role_id,scope_kind,scope_id) VALUES($1,'infrastructure-operator','datacenter',$2)`, actor.ID, site)
	must(err)
	submitScope := func(user auth.User, op string) (Job, error) {
		return service.SubmitScopedPower(ctx, user, resource, op, compute.PowerStart, false)
	}
	if _, err := submitScope(actor, delegated); !errors.Is(err, ErrNotFound) {
		t.Fatalf("passive grant enabled control: %v", err)
	}
	_, err = db.Exec(ctx, `UPDATE role_assignments SET scope_vm_power=true WHERE user_id=$1 AND scope_id=$2`, actor.ID, site)
	must(err)
	if _, err := submitScope(foreign, delegated); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign VM: %v", err)
	}
	if _, err := service.SubmitScopedPower(ctx, actor, resource, delegated, compute.PowerForceStop, false); !errors.Is(err, ErrInvalid) {
		t.Fatal("missing confirmation")
	}
	_, err = submitScope(actor, delegated)
	must(err)
	_, err = submitScope(actor, delegated)
	must(err)
	scoped, token, err := service.claim(ctx, PowerVM)
	must(err)
	if scoped.ID != delegated {
		t.Fatal("unexpected delegated job")
	}
	_, err = db.Exec(ctx, `DELETE FROM role_assignments WHERE user_id=$1 AND scope_id=$2`, actor.ID, site)
	must(err)
	must(service.execute(ctx, scoped, token))
	if status := id("SELECT status FROM jobs WHERE id=$1", delegated); status != "failed" {
		t.Fatalf("revoked operation: %s", status)
	}
	if _, err := submitScope(actor, delegated); !errors.Is(err, ErrNotFound) {
		t.Fatal("replay after revocation", err)
	}
	_, err = db.Exec(ctx, `INSERT INTO role_assignments(user_id,role_id,scope_kind,scope_id,scope_vm_power) VALUES($1,'infrastructure-operator','vm',$2,true)`, actor.ID, resource)
	must(err)
	direct := compute.NewID()
	_, err = submitScope(actor, direct)
	must(err)
	scoped, token, err = service.claim(ctx, PowerVM)
	must(err)
	called := false
	service.powerVM = func(_ context.Context, organization, target, guest string, input agent.PowerInput, _ func(agent.ShutdownProgress)) (agent.VMResult, error) {
		if organization != org || target != host || guest != vm || input.OperationID != direct || input.Action != compute.PowerStart {
			t.Fatal("incorrect scoped destination")
		}
		called = true
		return agent.VMResult{ID: vm, State: "running"}, nil
	}
	must(service.execute(ctx, scoped, token))
	if !called || id("SELECT status FROM jobs WHERE id=$1", direct) != "completed" {
		t.Fatal("direct grant failed")
	}
	_, err = db.Exec(ctx, `DELETE FROM role_assignments WHERE user_id=$1 AND scope_id=$2`, actor.ID, resource)
	must(err)
	shutdownID := compute.NewID()
	service.powerVM = func(_ context.Context, _, target, guest string, input agent.PowerInput, report func(agent.ShutdownProgress)) (agent.VMResult, error) {
		if target != host || guest != vm || input.OperationID != shutdownID || input.Action != compute.PowerShutdown || report == nil {
			t.Fatal("shutdown worker did not initialize progress reporting")
		}
		assertStage := func(expected string) {
			t.Helper()
			current, err := service.Get(ctx, org, shutdownID)
			must(err)
			if current.Status != "running" || current.Phase != expected {
				t.Fatalf("got status %q and phase %q, want running and %q", current.Status, current.Phase, expected)
			}
		}
		assertStage(shutdownDispatching)
		report(agent.ShutdownProgress{Accepted: true})
		assertStage(shutdownAccepted)
		report(agent.ShutdownProgress{Accepted: true, Requested: true})
		assertStage(shutdownRequested)
		report(agent.ShutdownProgress{Accepted: true})
		assertStage(shutdownRequested)
		return agent.VMResult{ID: guest, State: "stopped"}, nil
	}
	_, err = service.SubmitPower(ctx, actor, host, shutdownID, PowerRequest{VMID: vm, Action: compute.PowerShutdown}, false)
	must(err)
	claimed, lease, err = service.claim(ctx, PowerVM)
	must(err)
	must(service.execute(ctx, claimed, lease))
	detail, err = service.Get(ctx, org, shutdownID)
	must(err)
	if detail.Status != "completed" || detail.Phase != shutdownRequested {
		t.Fatalf("unexpected completed shutdown: %+v", detail)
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
	deleteID := compute.NewID()
	deletion := VMDeleteRequest{VMID: vm, VMDelete: agent.VMDelete{Revision: original.Revision(), Name: "Edited fixture", DiskPolicy: "delete"}}
	if _, err := service.SubmitDeleteVM(ctx, actor, host, deleteID, deletion); !errors.Is(err, ErrDeleteDiskPermission) {
		t.Fatalf("disk removal was allowed without its permission: %v", err)
	}
	admin := actor
	admin.Permissions = []string{DeleteDiskPermission}
	finishID := compute.NewID()
	finish := agent.FinishInstallationInput{
		ISOAttachment: compute.ISOAttachment{Name: "guest.iso", SHA256: original.Revision(), Temporary: true},
		KeepISO:       true,
	}
	_, err = service.SubmitFinishInstallation(ctx, admin, host, finishID, vm, finish)
	must(err)
	if _, err := service.SubmitDeleteVM(ctx, admin, host, deleteID, deletion); !errors.Is(err, ErrPowerBusy) {
		t.Fatalf("deletion entered while installation completion was queued: %v", err)
	}
	_, err = db.Exec(ctx, "UPDATE jobs SET status='completed' WHERE id=$1", finishID)
	must(err)
	_, err = service.SubmitDeleteVM(ctx, admin, host, deleteID, deletion)
	must(err)
	_, err = db.Exec(ctx, "UPDATE jobs SET attempts=$2 WHERE id=$1", deleteID, maxAttempts-1)
	must(err)
	// Simulate the busy window expiring in the database after the worker
	// took its timestamp. A retry must still be claimable.
	service.deleteVM = func(context.Context, string, string, string, agent.VMDeleteInput) (agent.VMDeleteResult, error) {
		_, err := db.Exec(ctx, "UPDATE jobs SET created_at=now()-interval '3 minutes' WHERE id=$1", deleteID)
		must(err)
		return agent.VMDeleteResult{}, agent.VMError{Code: "host_busy"}
	}
	claimed, lease, err = service.claim(ctx, DeleteVM)
	must(err)
	must(service.execute(ctx, claimed, lease))
	detail, err = service.Get(ctx, org, deleteID)
	must(err)
	if detail.Status != "retrying" || detail.Attempts != maxAttempts-1 {
		t.Fatalf("busy deletion exhausted the retry budget: %+v", detail)
	}
	_, err = db.Exec(ctx, "UPDATE jobs SET available_at=now() WHERE id=$1", deleteID)
	must(err)
	calls := 0
	ref := media.CacheReference{ID: compute.NewID(), SHA256: original.Revision()}
	service.deleteVM = func(_ context.Context, organization, target, guest string, input agent.VMDeleteInput) (agent.VMDeleteResult, error) {
		if organization != org || target != host || guest != vm || input.OperationID != deleteID || input.VMDelete != deletion.VMDelete {
			t.Fatal("worker received a different deletion")
		}
		calls++
		if calls == 1 {
			return agent.VMDeleteResult{}, agent.VMError{Code: "vm_delete_unknown"}
		}
		return agent.VMDeleteResult{ID: vm, Disk: "removed", TemporaryISO: &ref}, nil
	}
	claimed, lease, err = service.claim(ctx, DeleteVM)
	must(err)
	must(service.execute(ctx, claimed, lease))
	detail, err = service.Get(ctx, org, deleteID)
	must(err)
	if detail.Status != "recovery_required" {
		t.Fatalf("interrupted deletion did not require recovery: %+v", detail)
	}
	if _, err := service.SubmitPower(ctx, actor, host, compute.NewID(), change, false); !errors.Is(err, ErrPowerBusy) {
		t.Fatalf("power entered while deletion was unresolved: %v", err)
	}
	if _, err := service.SubmitFinishInstallation(ctx, admin, host, compute.NewID(), vm, finish); !errors.Is(err, ErrPowerBusy) {
		t.Fatalf("installation completion entered while deletion was unresolved: %v", err)
	}
	if replay, err := service.SubmitFinishInstallation(ctx, admin, host, finishID, vm, finish); err != nil || replay.Status != "completed" {
		t.Fatalf("installation completion replay lost its known result: %+v, %v", replay, err)
	}
	if err := service.ResumeDeleteVM(ctx, actor, deleteID); !errors.Is(err, ErrDeleteDiskPermission) {
		t.Fatalf("resume bypassed disk permission: %v", err)
	}
	must(service.ResumeDeleteVM(ctx, admin, deleteID))
	claimed, lease, err = service.claim(ctx, DeleteVM)
	must(err)
	must(service.execute(ctx, claimed, lease))
	detail, err = service.Get(ctx, org, deleteID)
	must(err)
	if detail.Status != "completed" || calls != 2 || id("SELECT present::text FROM host_resources WHERE host_id=$1 AND external_id=$2", host, vm) != "false" ||
		id("SELECT cache_id::text FROM iso_cleanup_candidates WHERE job_id=$1", deleteID) != ref.ID {
		t.Fatalf("resumed deletion did not retire the VM and queue eligible ISO cleanup: %+v", detail)
	}
	replayed, err := service.SubmitDeleteVM(ctx, admin, "", deleteID, deletion)
	must(err)
	if replayed.Status != "completed" {
		t.Fatalf("replayed deletion was requeued: %+v", replayed)
	}

	// Transfer authorization and recovery use the same persistent edit queue.
	recipient, donor := compute.NewID(), compute.NewID()
	for _, machine := range []string{recipient, donor} {
		id(`INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at)
			VALUES ($1,'vm',$2,'{"status":"stopped"}',now()) RETURNING id::text`, host, machine)
	}
	operator := actor
	operator.Permissions = []string{"vms.edit", MoveVMStoragePermission}
	transferID := compute.NewID()
	transfer := VMEditRequest{VMID: recipient, VMEdit: agent.VMEdit{Revision: original.Revision(),
		DataDiskTransfer: &compute.VMDataDiskTransfer{SourceVMID: donor, SourceRevision: original.Revision(), DiskID: compute.NewID()}}}
	if _, err := service.SubmitEditVM(ctx, actor, host, transferID, transfer); !errors.Is(err, ErrDataDiskTransferPermission) {
		t.Fatalf("disk transfer bypassed permission: %v", err)
	}
	if _, err := service.SubmitEditVM(ctx, operator, host, transferID, transfer); !errors.Is(err, ErrPowerUnavailable) {
		t.Fatalf("older host accepted a disk transfer: %v", err)
	}
	_, err = db.Exec(ctx, `UPDATE host_connections SET capabilities=capabilities || '{"vmDataDiskTransfer":true}'::jsonb WHERE id=$1`, host)
	must(err)
	otherDonor := transfer
	otherDonor.DataDiskTransfer = &compute.VMDataDiskTransfer{SourceVMID: compute.NewID(), SourceRevision: original.Revision(), DiskID: compute.NewID()}
	if _, err := service.SubmitEditVM(ctx, operator, host, transferID, otherDonor); !errors.Is(err, ErrNotFound) {
		t.Fatalf("disk donor outside the selected host was accepted: %v", err)
	}
	_, err = service.SubmitEditVM(ctx, operator, host, transferID, transfer)
	must(err)
	_, err = db.Exec(ctx, "UPDATE jobs SET attempts=$2 WHERE id=$1", transferID, maxAttempts-1)
	must(err)
	calls = 0
	service.editVM = func(_ context.Context, organization, hostID, guest string, input agent.VMEditInput) (agent.VMEditResult, error) {
		if organization != org || hostID != host || guest != recipient || input.OperationID != transferID ||
			input.DataDiskTransfer == nil || *input.DataDiskTransfer != *transfer.DataDiskTransfer {
			t.Fatal("resumed transfer changed its source, destination, disk or request")
		}
		calls++
		if calls == 1 {
			return agent.VMEditResult{}, agent.VMError{Code: "vm_data_disk_transfer_pending"}
		}
		return agent.VMEditResult{ID: guest, Revision: original.Revision()}, nil
	}
	claimed, lease, err = service.claim(ctx, EditVM)
	must(err)
	must(service.execute(ctx, claimed, lease))
	detail, err = service.Get(ctx, org, transferID)
	must(err)
	if detail.Status != "recovery_required" {
		t.Fatalf("interrupted disk transfer did not require recovery: %+v", detail)
	}
	if err := service.ResumeVMDataDiskTransfer(ctx, operator, editID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("transfer recovery accepted an unrelated edit: %v", err)
	}
	if err := service.ResumeVMDataDiskTransfer(ctx, actor, transferID); !errors.Is(err, ErrDataDiskTransferPermission) {
		t.Fatalf("transfer recovery bypassed permission: %v", err)
	}
	must(service.ResumeVMDataDiskTransfer(ctx, operator, transferID))
	claimed, lease, err = service.claim(ctx, EditVM)
	must(err)
	must(service.execute(ctx, claimed, lease))
	detail, err = service.Get(ctx, org, transferID)
	must(err)
	if detail.Status != "completed" || calls != 2 {
		t.Fatalf("transfer recovery did not complete: %+v", detail)
	}

	resizeID := compute.NewID()
	growth := DiskResizeRequest{VMID: recipient, DiskResize: agent.DiskResize{
		Revision: original.Revision(), DiskGiB: 48, DataDiskID: transfer.DataDiskTransfer.DiskID,
	}}
	if _, err := service.SubmitDiskResize(ctx, operator, host, resizeID, growth); !errors.Is(err, ErrPowerUnavailable) {
		t.Fatalf("older host accepted data disk resize: %v", err)
	}
	_, err = db.Exec(ctx, `UPDATE host_connections SET capabilities=capabilities || '{"vmDataDiskResize":true}'::jsonb WHERE id=$1`, host)
	must(err)
	_, err = service.SubmitDiskResize(ctx, operator, host, resizeID, growth)
	must(err)
	service.resizeVMDisk = func(_ context.Context, organization, hostID, vmID string, request agent.DiskResizeInput) (agent.DiskResizeResult, error) {
		if organization != org || hostID != host || vmID != recipient || request.OperationID != resizeID || request.DiskResize != growth.DiskResize {
			t.Fatal("data disk growth reached the wrong disk, VM or host")
		}
		return agent.DiskResizeResult{ID: vmID, Revision: original.Revision(), DiskGiB: request.DiskGiB, DataDiskID: request.DataDiskID}, nil
	}
	claimed, lease, err = service.claim(ctx, ResizeVMDisk)
	must(err)
	must(service.execute(ctx, claimed, lease))
	detail, err = service.Get(ctx, org, resizeID)
	must(err)
	if detail.Status != "completed" {
		t.Fatalf("data disk resize did not complete: %+v", detail)
	}

	removalID := compute.NewID()
	removal := VMEditRequest{VMID: recipient, VMEdit: agent.VMEdit{Revision: original.Revision(),
		DataDiskRemoval: &compute.VMDataDiskRemoval{DiskID: growth.DataDiskID, ConfirmName: "Confirmed fixture"}}}
	remover := actor
	remover.Permissions = []string{"vms.edit", DeleteDiskPermission}
	if _, err := service.SubmitEditVM(ctx, operator, host, removalID, removal); !errors.Is(err, ErrDeleteDiskPermission) {
		t.Fatalf("storage move permission authorized deletion: %v", err)
	}
	if _, err := service.SubmitEditVM(ctx, remover, host, removalID, removal); !errors.Is(err, ErrPowerUnavailable) {
		t.Fatalf("older host accepted data disk removal: %v", err)
	}
	_, err = db.Exec(ctx, `UPDATE host_connections SET capabilities=capabilities || '{"vmDataDiskRemoval":true}'::jsonb WHERE id=$1`, host)
	must(err)
	_, err = service.SubmitEditVM(ctx, remover, host, removalID, removal)
	must(err)
	_, err = db.Exec(ctx, "UPDATE jobs SET attempts=$2 WHERE id=$1", removalID, maxAttempts-1)
	must(err)
	calls = 0
	service.editVM = func(_ context.Context, organization, hostID, guest string, input agent.VMEditInput) (agent.VMEditResult, error) {
		if organization != org || hostID != host || guest != recipient || input.OperationID != removalID ||
			input.DataDiskRemoval == nil || *input.DataDiskRemoval != *removal.DataDiskRemoval {
			t.Fatal("resumed deletion changed the approval or target")
		}
		calls++
		if calls == 1 {
			return agent.VMEditResult{}, agent.VMError{Code: "vm_data_disk_remove_pending"}
		}
		return agent.VMEditResult{ID: guest, Revision: original.Revision()}, nil
	}
	claimed, lease, err = service.claim(ctx, EditVM)
	must(err)
	must(service.execute(ctx, claimed, lease))
	detail, err = service.Get(ctx, org, removalID)
	must(err)
	if detail.Status != "recovery_required" {
		t.Fatalf("interrupted deletion did not require recovery: %+v", detail)
	}
	if err := service.ResumeVMDataDiskTransfer(ctx, operator, removalID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("transfer recovery accepted a deletion: %v", err)
	}
	if err := service.ResumeVMDataDiskRemoval(ctx, operator, removalID); !errors.Is(err, ErrDeleteDiskPermission) {
		t.Fatalf("deletion recovery bypassed permission: %v", err)
	}
	must(service.ResumeVMDataDiskRemoval(ctx, remover, removalID))
	claimed, lease, err = service.claim(ctx, EditVM)
	must(err)
	must(service.execute(ctx, claimed, lease))
	detail, err = service.Get(ctx, org, removalID)
	must(err)
	if detail.Status != "completed" || calls != 2 {
		t.Fatalf("deletion recovery did not complete: %+v", detail)
	}
}
