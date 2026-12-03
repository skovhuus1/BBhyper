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
	"virtualization-platform/backend/media"
	"virtualization-platform/backend/secrets"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
	"virtualization-platform/storage-engine"
)

func TestVMStoragePolicyQueue(t *testing.T) {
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
	org := value("INSERT INTO organizations (name) VALUES ('Storage policies lab') RETURNING id::text")
	other := value("INSERT INTO organizations (name) VALUES ('Other storage policies lab') RETURNING id::text")
	actor := auth.User{OrganizationID: org, ID: value(
		"INSERT INTO users (organization_id,email,password_hash) VALUES ($1,$2,'test') RETURNING id::text", org, "policy-"+org+"@example.org")}
	site := value("INSERT INTO datacenters (organization_id,name) VALUES ($1,'Storage policies lab') RETURNING id::text", org)
	host := value(`INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,
		hostname,version,kernel,capabilities,status,last_attempt,last_contact)
		VALUES ($1,$2,gen_random_uuid(),'Storage policies host','https://fixture.invalid','fixture','1','6.12',
		'{"vmCreate":true,"vmEdit":true,"isoUrl":true,"zfs":{"state":"available","vmPolicies":true,"pools":[
			{"name":"solo","guid":"1","health":"ONLINE","vmVolumeAvailableBytes":68719476736,"vmPlacement":{"vdevFailures":0,"solidState":false}},
			{"name":"mirror","guid":"2","health":"ONLINE","vmVolumeAvailableBytes":21474836480,"vmPlacement":{"vdevFailures":1,"solidState":true}}
		]}}','reachable',now(),now()) RETURNING id::text`, org, site)
	vault, err := secrets.New(make([]byte, 32))
	must(err)
	s := &Service{db: db, vault: vault}
	fast, err := s.SaveVMStoragePolicy(ctx, actor, VMStoragePolicy{ID: compute.NewID(), Name: "Fast",
		Requirements: storage.VMStorageRequirements{VMStorageConstraints: storage.VMStorageConstraints{
			Media: storage.VMStorageSolidState, VdevFailures: 1, MinimumFreeGiB: 4,
		}}})
	must(err)
	archive, err := s.SaveVMStoragePolicy(ctx, actor, VMStoragePolicy{ID: compute.NewID(), Name: "Archive",
		Requirements: storage.VMStorageRequirements{
			VMStorageConstraints: storage.VMStorageConstraints{Media: storage.VMStorageAny}, PoolGUIDs: []string{"1"},
		}})
	must(err)
	foreign, err := s.ListVMStoragePolicies(ctx, other)
	must(err)
	if len(foreign) != 0 {
		t.Fatalf("leaked policies between organizations: %+v", foreign)
	}
	fastID := compute.NewID()
	fastVM := agent.VMRequest{Name: "Protected guest", VCPUs: 1, MemoryMiB: 256, DiskGiB: 16,
		StoragePolicyID: fast.ID, StoragePolicyRevision: fast.Revision}
	expectPlacement := func(job Job, guid string, policy VMStoragePolicy) {
		t.Helper()
		var request agent.VMRequest
		must(json.Unmarshal(job.Request, &request))
		if request.StoragePlacement == nil || request.StoragePlacement.PoolGUID != guid ||
			request.StoragePlacement.Policy.Revision != policy.Revision || request.StoragePlacement.Policy.ID != policy.ID {
			t.Fatalf("VM was assigned the wrong policy or pool: %+v", request.StoragePlacement)
		}
	}
	job, err := s.SubmitVM(ctx, actor, host, fastID, fastVM)
	must(err)
	expectPlacement(job, "2", fast)
	mediaID := compute.NewID()
	iso := ISOInput{Request: media.Request{URL: "https://example.org/fixture.iso", Name: "fixture.iso"}}
	job, err = s.SubmitVMWithMedia(ctx, actor, host, mediaID, fastVM, iso)
	must(err)
	if job.Kind != CreateVMWithMedia || job.Status != "queued" {
		t.Fatalf("VM with pending ISO was not queued: %+v", job)
	}
	expectPlacement(job, "2", fast)
	archiveVM := fastVM
	archiveVM.Name, archiveVM.StoragePolicyID = "Archive guest", archive.ID
	job, err = s.SubmitVM(ctx, actor, host, compute.NewID(), archiveVM)
	must(err)
	expectPlacement(job, "1", archive)

	existing := func(guid string) string {
		t.Helper()
		vm := compute.NewID()
		_, err := db.Exec(ctx, `INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at)
			VALUES ($1,'vm',$2,jsonb_build_object('systemDiskZfsPoolGuid',$3::text),now())`, host, vm, guid)
		must(err)
		return vm
	}
	mirrorVM, soloVM := existing("2"), existing("1")
	editID := compute.NewID()
	edit := VMEditRequest{VMID: mirrorVM, VMEdit: agent.VMEdit{Name: "Existing VM", VCPUs: 1, MemoryMiB: 256,
		Revision: strings.Repeat("a", 64), StoragePolicy: &agent.VMStoragePolicyEdit{ID: fast.ID, Revision: fast.Revision}}}
	expectEdit := func(job Job) {
		t.Helper()
		var saved VMEditRequest
		must(json.Unmarshal(job.Request, &saved))
		if saved.StoragePolicy == nil || saved.StoragePolicy.Placement == nil ||
			saved.StoragePolicy.Placement.Policy.Revision != fast.Revision || saved.StoragePolicy.Placement.PoolGUID != "2" {
			t.Fatalf("edit did not retain the approved revision and current pool: %+v", saved.StoragePolicy)
		}
	}
	job, err = s.SubmitEditVM(ctx, actor, host, editID, edit)
	must(err)
	expectEdit(job)
	soloEdit := edit
	soloEdit.VMID = soloVM
	var editFailure agent.VMError
	if _, err := s.SubmitEditVM(ctx, actor, host, compute.NewID(), soloEdit); !errors.As(err, &editFailure) ||
		editFailure.Code != storage.VMStoragePolicyMismatch {
		t.Fatalf("edit accepted a policy on an incompatible existing pool: %v", err)
	}

	mismatch := fastVM
	mismatch.ZFSPoolGUID = "1"
	missingCapacity := fastVM
	missingCapacity.DiskGiB = 17
	for _, tt := range []struct {
		input agent.VMRequest
		code  string
	}{{mismatch, storage.VMStoragePolicyMismatch}, {missingCapacity, storage.VMStorageCapacity}} {
		jobID := compute.NewID()
		var failure agent.VMError
		if _, err := s.SubmitVM(ctx, actor, host, jobID, tt.input); !errors.As(err, &failure) || failure.Code != tt.code {
			t.Fatalf("expected %q for rejected VM, got %v", tt.code, err)
		}
		if count := value("SELECT count(*)::text FROM jobs WHERE id=$1", jobID); count != "0" {
			t.Fatalf("rejected VM was queued: %s", jobID)
		}
	}
	fast.Name = "Fast after editing"
	updated, err := s.SaveVMStoragePolicy(ctx, actor, fast)
	must(err)
	if updated.Revision != fast.Revision+1 {
		t.Fatal("editing did not create a new revision")
	}
	if name := value("SELECT name FROM vm_storage_policy_revisions WHERE policy_id=$1 AND revision=$2",
		fast.ID, fast.Revision); name != "Fast" {
		t.Fatalf("the old policy revision did not keep its original name: %q", name)
	}
	var failure agent.VMError
	if _, err := s.SubmitVM(ctx, actor, host, compute.NewID(), fastVM); !errors.As(err, &failure) || failure.Code != "vm_storage_policy_changed" {
		t.Fatalf("an unseen policy revision was assigned: %v", err)
	}
	must(s.ArchiveVMStoragePolicy(ctx, actor, updated.ID, updated.Revision))
	job, err = s.SubmitEditVM(ctx, actor, host, editID, edit)
	must(err)
	expectEdit(job)
	_, err = db.Exec(ctx, `UPDATE jobs SET status='completed' WHERE id=$1`, editID)
	must(err)
	edit.StoragePolicy = &agent.VMStoragePolicyEdit{}
	_, err = s.SubmitEditVM(ctx, actor, host, compute.NewID(), edit)
	must(err)
	job, err = s.SubmitVM(ctx, actor, host, fastID, fastVM)
	must(err)
	expectPlacement(job, "2", fast)
	job, err = s.SubmitVMWithMedia(ctx, actor, host, mediaID, fastVM, iso)
	must(err)
	expectPlacement(job, "2", fast)
	if _, err := s.SubmitVM(ctx, actor, host, compute.NewID(), fastVM); !errors.As(err, &failure) || failure.Code != "vm_storage_policy_missing" {
		t.Fatalf("an archived policy was assigned to a new VM: %v", err)
	}

	t.Run("moves retain the applied policy and recover after capacity returns", func(t *testing.T) {
		moveVM, moveID := compute.NewID(), compute.NewID()
		revision := strings.Repeat("b", 64)
		capacity := int64(16 << 30)
		observation := agent.Resource{Kind: "vm", ExternalID: moveVM, Status: "stopped", ConfigurationRevision: revision,
			TotalDisk: &capacity, SystemDiskZFSPoolGUID: "2", StoragePolicy: fast.placement("2").Policy}
		_, err := db.Exec(ctx, `INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at)
			VALUES ($1,'vm',$2,$3,now())`, host, moveVM, observation)
		must(err)
		_, err = db.Exec(ctx, `UPDATE host_connections SET capabilities=jsonb_set(
			jsonb_set(capabilities,'{vmStorageMove}','true'),'{zfs,pools,2}',
			'{"name":"mirror2","guid":"3","health":"ONLINE","vmVolumeAvailableBytes":536870912,
			"vmPlacement":{"vdevFailures":1,"solidState":true}}'::jsonb) WHERE id=$1`, host)
		must(err)
		request := VMStorageMoveRequest{VMID: moveVM, Revision: revision}
		queued, err := s.SubmitVMStorageMove(ctx, actor, host, moveID, request)
		must(err)
		if queued.Status != "queued" {
			t.Fatalf("automatic move was not queued: %+v", queued)
		}
		_, err = db.Exec(ctx, `UPDATE host_connections SET capabilities=capabilities||'{"vmPower":true}' WHERE id=$1`, host)
		must(err)
		if _, err := s.SubmitPower(ctx, actor, host, compute.NewID(), PowerRequest{VMID: moveVM, Action: "start"}, true); !errors.Is(err, ErrPowerBusy) {
			t.Fatalf("accepted a conflicting power operation during storage migration: %v", err)
		}
		calls := 0
		s.moveVMStorage = func(_ context.Context, gotOrg, gotHost, gotID string, spec compute.StorageMoveSpec) (compute.StorageMoveStatus, error) {
			t.Helper()
			if gotOrg != org || gotHost != host || gotID != moveID || spec.DestinationPoolGUID != "3" ||
				spec.Requirements.VMStorageConstraints != fast.Requirements.VMStorageConstraints || spec.Generation != uint32(calls) {
				t.Fatalf("unexpected host request %+v", spec)
			}
			calls++
			if calls == 1 {
				return compute.StorageMoveStatus{State: "paused", ErrorCode: storage.VMStorageCapacity}, nil
			}
			return compute.StorageMoveStatus{State: "completed", Move: compute.StorageMoveReceipt{
				OperationID: moveID, PreviousRevision: revision, Source: storage.VMVolumeRef{PoolGUID: "2", VolumeGUID: "20"},
				Destination: storage.VMVolumeRef{PoolGUID: "3", VolumeGUID: "30"}, CheckpointGUID: "500", SourceReleased: true,
			}}, nil
		}
		next := func() Detail {
			t.Helper()
			job, lease, err := s.claim(ctx, MoveVMStorage)
			must(err)
			if job.ID != moveID {
				t.Fatalf("unexpected claimed job %s, expected %s", job.ID, moveID)
			}
			must(s.execute(ctx, job, lease))
			detail, err := s.Get(ctx, org, moveID)
			must(err)
			return detail
		}
		if paused := next(); paused.Status != "recovery_required" || paused.ErrorCode != storage.VMStorageCapacity || calls != 0 {
			t.Fatalf("an incompatible or undersized pool was dispatched: %+v, calls %d", paused, calls)
		}
		if err := s.ResumeVMStorageMove(ctx, auth.User{OrganizationID: other}, moveID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("another organization could find a paused move: %v", err)
		}
		_, err = db.Exec(ctx, `UPDATE host_connections SET capabilities=jsonb_set(capabilities,
			'{zfs,pools,2,vmVolumeAvailableBytes}','34359738368') WHERE id=$1`, host)
		must(err)
		must(s.ResumeVMStorageMove(ctx, actor, moveID))
		if paused := next(); paused.Status != "recovery_required" || paused.Phase != storageMovePaused || calls != 1 {
			t.Fatalf("host capacity pause was not recorded: %+v, calls %d", paused, calls)
		}
		must(s.ResumeVMStorageMove(ctx, actor, moveID))
		completed := next()
		var move compute.StorageMoveReceipt
		must(json.Unmarshal(completed.Result, &move))
		if completed.Status != "completed" || calls != 2 || move.Destination.VolumeGUID != "30" {
			t.Fatalf("the same bound move did not complete after recovery: %+v, calls %d", completed, calls)
		}
		if replay, err := s.SubmitVMStorageMove(ctx, actor, host, moveID, request); err != nil || replay.Status != "completed" {
			t.Fatalf("submitting the same request did not return the saved result: %+v, %v", replay, err)
		}
	})

	t.Run("live moves preserve the job until the host confirms cancellation", func(t *testing.T) {
		vm, id := compute.NewID(), compute.NewID()
		revision := strings.Repeat("c", 64)
		capacity := int64(4 << 30)
		observation := agent.Resource{Kind: "vm", ExternalID: vm, Status: "running", ConfigurationRevision: revision,
			TotalDisk: &capacity, SystemDiskZFSPoolGUID: "1"}
		_, err := db.Exec(ctx, `INSERT INTO host_resources(host_id,kind,external_id,observed_state,observed_at)
			VALUES ($1,'vm',$2,$3,now())`, host, vm, observation)
		must(err)
		input := VMStorageMoveRequest{VMID: vm, Live: true, Revision: revision, DestinationPoolGUID: "2"}
		if _, err := s.SubmitVMStorageMove(ctx, actor, host, id, input); !errors.Is(err, ErrPowerUnavailable) {
			t.Fatalf("host without the live capability accepted a move: %v", err)
		}
		_, err = db.Exec(ctx, `UPDATE host_connections SET capabilities=capabilities||'{"vmStorageLiveMove":true}' WHERE id=$1`, host)
		must(err)
		_, err = s.SubmitVMStorageMove(ctx, actor, host, id, input)
		must(err)
		if err := s.CancelLiveVMStorageMove(ctx, auth.User{OrganizationID: other}, id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("another organization could cancel the live move: %v", err)
		}
		var calls []compute.StorageMoveSpec
		s.moveVMStorage = func(_ context.Context, gotOrg, gotHost, gotID string, spec compute.StorageMoveSpec) (compute.StorageMoveStatus, error) {
			if gotOrg != org || gotHost != host || gotID != id || !spec.Live || spec.DestinationPoolGUID != "2" {
				t.Fatalf("unexpected live storage request: %+v", spec)
			}
			calls = append(calls, spec)
			if len(calls) == 1 {
				// The cancellation arrives while a worker is recording a host pause.
				must(s.CancelLiveVMStorageMove(ctx, actor, id))
				return compute.StorageMoveStatus{State: "paused", ErrorCode: "vm_storage_move_unknown"}, nil
			}
			if !spec.Cancel {
				t.Fatalf("management lost the request to cancel: %+v", spec)
			}
			if len(calls) == 2 {
				return compute.StorageMoveStatus{State: "paused", ErrorCode: "vm_storage_move_unknown"}, nil
			}
			return compute.StorageMoveStatus{State: "canceled"}, nil
		}
		next := func(expected string) Detail {
			t.Helper()
			job, lease, err := s.claim(ctx, MoveVMStorage)
			must(err)
			if job.ID != id {
				t.Fatalf("claim selected a different move: %s", job.ID)
			}
			must(s.execute(ctx, job, lease))
			detail, err := s.Get(ctx, org, id)
			must(err)
			if detail.Status != expected {
				t.Fatalf("job status %s, expected %s", detail.Status, expected)
			}
			return detail
		}
		next("queued")
		next("recovery_required")
		if err := s.ResumeVMStorageMove(ctx, actor, id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("the offline route could resume the live job: %v", err)
		}
		if _, err := s.SubmitPower(ctx, actor, host, compute.NewID(), PowerRequest{VMID: vm, Action: "reboot"}, true); !errors.Is(err, ErrPowerBusy) {
			t.Fatalf("a guest action bypassed unresolved cleanup: %v", err)
		}
		must(s.ResumeLiveVMStorageMove(ctx, actor, id))
		final := next("canceled")
		if len(calls) != 3 || calls[0].Cancel || calls[1].Generation != 0 || calls[2].Generation != 1 ||
			final.Events[len(final.Events)-1].Status != "canceled" {
			t.Fatalf("unexpected cancel and confirmation flow: calls %+v, events %+v", calls, final.Events)
		}
		must(s.CancelLiveVMStorageMove(ctx, actor, id))

		t.Run("late cancellation keeps the committed result", func(t *testing.T) {
			id = compute.NewID()
			_, err := s.SubmitVMStorageMove(ctx, actor, host, id, input)
			must(err)
			calls = nil
			s.moveVMStorage = func(_ context.Context, _, _, _ string, spec compute.StorageMoveSpec) (compute.StorageMoveStatus, error) {
				calls = append(calls, spec)
				if len(calls) == 1 {
					return compute.StorageMoveStatus{State: "pending"}, nil
				}
				if spec.Cancel {
					return compute.StorageMoveStatus{}, agent.VMError{Code: "vm_storage_live_cancel_committed"}
				}
				return compute.StorageMoveStatus{State: "completed", Move: compute.StorageMoveReceipt{
					OperationID: id, PreviousRevision: revision,
					Source: storage.VMVolumeRef{PoolGUID: "1", VolumeGUID: "10"}, Destination: storage.VMVolumeRef{PoolGUID: "2", VolumeGUID: "20"},
					CheckpointGUID: "51", SourceSealGUID: "52", SourceReleased: true,
				}}, nil
			}
			next("queued")
			must(s.CancelLiveVMStorageMove(ctx, actor, id))
			final := next("completed")
			if len(calls) != 3 || !calls[1].Cancel || calls[2].Cancel ||
				final.Events[len(final.Events)-2].Status != "cancel_rejected" {
				t.Fatalf("cutover was not reconciled: calls %+v, events %+v", calls, final.Events)
			}
			if err := s.CancelLiveVMStorageMove(ctx, actor, id); !errors.Is(err, ErrStorageMoveCannotCancel) {
				t.Fatalf("the completed move could still be canceled: %v", err)
			}
		})
	})
}
