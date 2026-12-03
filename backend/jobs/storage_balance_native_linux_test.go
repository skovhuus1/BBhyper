//go:build linux

package jobs

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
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

func TestNativeAutomaticStorageBalancing(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_ZFS_BALANCE") != "1" || os.Geteuid() != 0 {
		t.Skip("requires a disposable Linux node with OpenZFS, BBHyper units and PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	run := func(name string, args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v: %s", name, args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	base := t.TempDir()
	vmID := compute.NewID()
	makePool := func(prefix string) (string, string) {
		t.Helper()
		name := "bbh-auto-" + prefix + "-" + vmID[:8]
		left, right := filepath.Join(base, prefix+"-a"), filepath.Join(base, prefix+"-b")
		run("truncate", "-s", "4G", left, right)
		run("zpool", "create", "-o", "cachefile=none", "-m", "none", name, "mirror", left, right)
		t.Cleanup(func() {
			if out, err := exec.Command("zpool", "destroy", name).CombinedOutput(); err != nil {
				t.Errorf("remove disposable mirror: %v: %s", err, out)
			}
		})
		return name, run("zpool", "get", "-Hp", "-o", "value", "guid", name)
	}
	source, sourceGUID := makePool("src")
	destination, destinationGUID := makePool("dst")
	const size = 1 << 30
	volume, err := storage.CreateVMVolume(ctx, vmID, sourceGUID, size)
	must(err)
	pattern := bytes.Repeat([]byte{0x31, 0x7d, 0xa2, 0x62}, 1024)
	file, err := storage.OpenVMVolumeDevice(ctx, vmID, volume.Ref, size)
	must(err)
	_, writeErr := file.WriteAt(pattern, 1<<20)
	closeErr := file.Close()
	must(errors.Join(writeErr, closeErr))
	run("zfs", "snapshot", volume.Dataset+"@before-balancing")
	snapshotGUID := run("zfs", "get", "-Hp", "-o", "value", "guid", volume.Dataset+"@before-balancing")

	dsn := os.Getenv("BBHYPER_TEST_VM_POWER_DB")
	if dsn == "" {
		t.Fatal("a disposable PostgreSQL instance is required")
	}
	db, err := pgxpool.New(ctx, dsn)
	must(err)
	defer db.Close()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	must(migrations.Apply(ctx, db, log))
	value := func(query string, args ...any) string {
		t.Helper()
		var result string
		must(db.QueryRow(ctx, query, args...).Scan(&result))
		return result
	}
	update := func(query string, args ...any) {
		t.Helper()
		_, err := db.Exec(ctx, query, args...)
		must(err)
	}
	org := value("INSERT INTO organizations (name) VALUES ('Native balancing test') RETURNING id::text")
	actor := auth.User{OrganizationID: org, ID: value(`INSERT INTO users (organization_id,email,password_hash)
		VALUES ($1,$2,'test') RETURNING id::text`, org, "native-balance-"+org+"@example.org")}
	update(`INSERT INTO role_assignments (user_id,role_id,scope_kind,scope_id) VALUES ($1,'storage-admin','organization',$2)`, actor.ID, org)
	site := value("INSERT INTO datacenters (organization_id,name) VALUES ($1,'Native balancing') RETURNING id::text", org)
	node := agent.Linux{AgentID: compute.NewID(), Version: "0.1.0"}
	host := value(`INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,
		hostname,version,kernel,capabilities,status,last_attempt,last_contact)
		VALUES ($1,$2,$3,'Native ZFS','https://fixture.invalid','fixture','1','6.12','{}','reachable',now(),now())
		RETURNING id::text`, org, site, node.AgentID)
	service := &Service{db: db, moveVMStorage: func(ctx context.Context, organization, hostID, id string,
		input compute.StorageMoveSpec,
	) (compute.StorageMoveStatus, error) {
		if organization != org || hostID != host || input.VMID != vmID {
			return compute.StorageMoveStatus{}, errors.New("balancer routed the move to a different guest or host")
		}
		return node.MoveVMStorage(ctx, id, input)
	}}
	policy, err := service.SaveVMStoragePolicy(ctx, actor, VMStoragePolicy{ID: compute.NewID(), Name: "Native mirror",
		AutomaticBalancing: true, Requirements: storage.VMStorageRequirements{PoolGUIDs: []string{sourceGUID, destinationGUID},
			VMStorageConstraints: storage.VMStorageConstraints{Media: storage.VMStorageAny, VdevFailures: 1, MinimumFreeGiB: 1}}})
	must(err)
	definition := compute.Definition{Version: compute.ZFSVolumeVersion, ID: vmID, Name: "Native balancing test",
		VCPUs: 1, MemoryMiB: 192, DiskGiB: 1, ZFSVolume: volume.Ref, StoragePolicy: policy.placement(sourceGUID).Policy}
	must(compute.Save(compute.DefinitionsDir, definition))
	t.Cleanup(func() {
		if err := os.Remove(filepath.Join(compute.DefinitionsDir, vmID+".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Error(err)
		}
	})
	refresh := func() {
		t.Helper()
		snapshot, err := node.Inventory(ctx)
		must(err)
		if !snapshot.Capabilities.VMStorageMove {
			t.Fatalf("native host cannot move a system disk: %+v", snapshot.Capabilities)
		}
		update("UPDATE host_connections SET capabilities=$2,last_contact=now() WHERE id=$1", host, snapshot.Capabilities)
		for _, resource := range snapshot.Resources {
			if resource.Kind == "vm" && resource.ExternalID == vmID && resource.Status == "stopped" {
				update(`INSERT INTO host_resources (host_id,kind,external_id,observed_state,observed_at) VALUES ($1,'vm',$2,$3,now())
					ON CONFLICT (host_id,kind,external_id) DO UPDATE SET observed_state=EXCLUDED.observed_state,observed_at=EXCLUDED.observed_at`,
					host, vmID, resource)
				return
			}
		}
		t.Fatal("native inventory did not report the stopped VM")
	}
	refresh()
	if queued, err := service.scheduleStorageBalance(ctx); err != nil || queued {
		t.Fatalf("balancing was queued with healthy source capacity: %t, %v", queued, err)
	}
	run("zfs", "create", "-o", "reservation=2500M", source+"/pressure")
	run("zfs", "create", "-o", "reservation=3G", destination+"/pressure")
	refresh()

	worker, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		service.Run(worker, log, MoveVMStorage)
	}()
	defer func() { stop(); <-done }()
	queued, err := service.scheduleStorageBalance(ctx)
	if err != nil || !queued {
		t.Fatalf("balancing was not queued below the policy reserve: %t, %v", queued, err)
	}
	id := value(`SELECT id::text FROM jobs WHERE host_id=$1 AND kind='vm.storage.move' AND request->>'vmId'=$2`, host, vmID)
	t.Cleanup(func() {
		_ = exec.Command("systemctl", "stop", "bbhyper-vm-storage-move@"+id+".service").Run()
		if err := os.RemoveAll(filepath.Join(compute.DefinitionsDir, ".storage-moves", id)); err != nil {
			t.Error(err)
		}
	})
	await := func(want string) Job {
		t.Helper()
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		for {
			detail, err := service.Get(ctx, org, id)
			must(err)
			if detail.Status == want {
				return detail.Job
			}
			if detail.Status == "failed" || detail.Status == "recovery_required" {
				t.Fatalf("unexpected move outcome: %s %s", detail.Status, detail.ErrorCode)
			}
			select {
			case <-tick.C:
			case <-ctx.Done():
				t.Fatalf("waiting for %s: %v", want, ctx.Err())
			}
		}
	}
	if paused := await("recovery_required"); paused.ErrorCode != storage.VMStorageCapacity {
		t.Fatalf("unexpected pause under destination pressure: %s", paused.ErrorCode)
	}
	unchanged, err := compute.Load(compute.DefinitionsDir, vmID)
	must(err)
	if unchanged.ZFSVolume != volume.Ref {
		t.Fatal("pausing the move changed the guest's active volume")
	}
	run("zfs", "destroy", destination+"/pressure")
	refresh()
	must(service.ResumeVMStorageMove(ctx, actor, id))
	await("completed")
	moved, err := compute.Load(compute.DefinitionsDir, vmID)
	must(err)
	if moved.ZFSVolume.PoolGUID != destinationGUID || moved.StoragePolicy != definition.StoragePolicy ||
		moved.StorageMove.OperationID != id || !moved.StorageMove.SourceReleased {
		t.Fatalf("unexpected definition after native balancing: %+v", moved)
	}
	if _, err := storage.ReadVMVolume(ctx, vmID, volume.Ref); !errors.Is(err, storage.ErrVMVolumeNotFound) {
		t.Fatalf("original capacity was not released: %v", err)
	}
	if guid := run("zfs", "get", "-Hp", "-o", "value", "guid", destination+"/bbhyper-vm-"+vmID+"@before-balancing"); guid != snapshotGUID {
		t.Fatalf("the original snapshot GUID changed: %s", guid)
	}
	disk, err := storage.OpenVMVolumeForRead(ctx, vmID, moved.ZFSVolume, size)
	must(err)
	actual := make([]byte, len(pattern))
	_, err = disk.ReadAt(actual, 1<<20)
	must(errors.Join(err, disk.Close()))
	if !bytes.Equal(actual, pattern) {
		t.Fatal("the destination did not contain the original disk data")
	}
	t.Logf("automatic job %s paused below policy capacity, then verified the native snapshot and guest disk", id)
}
