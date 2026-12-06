//go:build linux

package compute

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/storage-engine"
)

func TestNativeLiveMigrationDiskReservation(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_ZFS") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root and a disposable OpenZFS pool")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	run := func(command string, args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, command, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %s: %v: %s", command, args[0], err, out)
		}
		return strings.TrimSpace(string(out))
	}
	base, definitions := t.TempDir(), t.TempDir()
	pool := "bbh-incoming-test-" + NewID()[:8]
	image := filepath.Join(base, "pool.raw")
	run("truncate", "-s", "4G", image)
	run("zpool", "create", "-o", "cachefile=none", "-m", "none", pool, image)
	t.Cleanup(func() {
		if out, err := exec.Command("zpool", "destroy", pool).CombinedOutput(); err != nil {
			t.Errorf("remove private test pool %s: %v: %s", pool, err, out)
		}
	})
	poolGUID := run("zpool", "get", "-Hp", "-o", "value", "guid", pool)

	id, operation := NewID(), NewID()
	move := cluster.Handoff{ID: operation, LiveMigration: true,
		Previous: cluster.Claim{VM: cluster.VM{ClusterID: NewID(), ID: id}, Generation: 1,
			Owner: cluster.NodeBoot{NodeID: NewID(), BootID: NewID()}},
		Destination: cluster.NodeBoot{NodeID: NewID(), BootID: NewID()}}
	vm := Definition{Version: ClusterVersion, ID: id, Name: "Disposable incoming zvol", VCPUs: 1, MemoryMiB: 192, DiskGiB: 1,
		ZFSVolume: storage.VMVolumeRef{PoolGUID: "1", VolumeGUID: "2"}, Ownership: move.Previous}
	prepare := LiveMigrationPreparation{Handoff: move, DefinitionRevision: vm.Revision()}
	input := LiveMigrationDiskTarget{
		Target: LiveMigrationTarget{Preparation: prepare, Definition: vm, CPU: LiveMigrationCPU{
			Machine: "pc-q35-10.0", Fingerprint: strings.Repeat("a", 64), TSCFrequency: 2_500_000_000,
		}},
		PoolGUID: poolGUID, Constraints: storage.VMStorageConstraints{Media: storage.VMStorageAny},
	}

	reserve := func(input LiveMigrationDiskTarget) (receipt LiveMigrationDiskReservation, err error) {
		err = WithDefinitionLock(ctx, definitions, true, func() error {
			receipt, err = reserveLiveMigrationDisk(ctx, definitions, input)
			return err
		})
		return receipt, err
	}
	discard := func(input LiveMigrationPreparation) error {
		return WithDefinitionLock(ctx, definitions, true, func() error {
			return discardLiveMigrationDiskReservation(ctx, definitions, input)
		})
	}
	receipt, err := reserve(input)
	if err != nil || !receipt.ValidFor(input) {
		t.Fatalf("receiver disk reservation: %+v, %v", receipt, err)
	}
	name := pool + "/bbhyper-incoming-" + operation
	if got := run("zfs", "get", "-Hp", "-o", "value,source", "org.bbhyper:vm-migration", name); got != operation+"\tlocal" {
		t.Fatalf("unexpected operation property %q", got)
	}
	if _, err := storage.ReadVMVolume(ctx, id, receipt.Destination); !errors.Is(err, storage.ErrVMVolumeNotFound) {
		t.Fatalf("ordinary VM lookup exposed the reserved disk: %v", err)
	}
	if err := checkNoLiveMigrationDiskReservation(definitions, id); !errors.Is(err, ErrLiveMigrationDestinationBusy) {
		t.Fatalf("ordinary shared-disk preparation was not blocked: %v", err)
	}
	permit := LiveMigrationVMRequest{Handoff: move, DefinitionRevision: prepare.DefinitionRevision,
		Invocation: strings.Repeat("b", 32), CPU: input.Target.CPU, DestinationDisk: receipt.Destination}
	request := zfsDiskRequest(vm, &permit)
	wrongInvocation := permit
	wrongInvocation.Invocation = strings.Repeat("c", 32)
	if _, err := openReservedMigrationDiskRequest(ctx, definitions, vm, wrongInvocation, request); !errors.Is(err, ErrLiveMigrationDiskReservation) {
		t.Fatalf("a different invocation used the broker request: %v", err)
	}
	if _, err := openReservedMigrationDiskRequest(ctx, definitions, vm, permit, zfsDiskRequest(vm, nil)); !errors.Is(err, ErrLiveMigrationDiskReservation) {
		t.Fatalf("the ordinary disk request opened the reserved volume: %v", err)
	}
	pinned, err := openReservedMigrationDiskRequest(ctx, definitions, vm, permit, request)
	if err != nil {
		t.Fatalf("the reserved zvol descriptor was not available: %v", err)
	}
	if pinned.Name() != name {
		_ = pinned.Close()
		t.Fatalf("the broker opened %q instead of %q", pinned.Name(), name)
	}
	if err := pinned.Close(); err != nil {
		t.Fatal(err)
	}
	journal := liveMigrationDiskRecordName(id)
	var record liveMigrationDiskRecord
	if err := readPrivateJobRecord(definitions, journal, &record); err != nil || record.VolumeGUID != receipt.Destination.VolumeGUID {
		t.Fatalf("target GUID was not recorded: %+v, %v", record, err)
	}

	// Model a restart between native success and writing the ACK record.
	record.VolumeGUID = ""
	if err := savePrivateJobRecord(definitions, journal, record, true); err != nil {
		t.Fatal(err)
	}
	if retry, err := reserve(input); err != nil || retry != receipt {
		t.Fatalf("lost response allocated a new zvol: %+v, %v", retry, err)
	}
	changed := input
	changed.Constraints.MinimumFreeGiB = 1
	if _, err := reserve(changed); !errors.Is(err, ErrLiveMigrationDiskReservation) {
		t.Fatalf("a retry replaced the recorded storage policy: %v", err)
	}
	wrong := prepare
	wrong.Handoff.ID = NewID()
	if err := discard(wrong); !errors.Is(err, ErrLiveMigrationDiskReservation) {
		t.Fatalf("another migration could discard the reserved zvol: %v", err)
	}

	kept := pool + "/bbh-original-" + operation
	run("zfs", "rename", name, kept)
	run("zfs", "create", "-b", "16K", "-o", "volmode=dev",
		"-o", "org.bbhyper:vm-disk="+id, "-o", "org.bbhyper:vm-migration="+operation, "-V", "1G", name)
	replacement := run("zfs", "get", "-Hp", "-o", "value", "guid", name)
	if _, err := reserve(input); !errors.Is(err, storage.ErrVMVolumeChanged) {
		t.Fatalf("a replaced zvol was accepted for the same migration: %v", err)
	}
	if err := discard(prepare); !errors.Is(err, storage.ErrVMVolumeChanged) {
		t.Fatalf("discard accepted a replacement zvol: %v", err)
	}
	if got := run("zfs", "get", "-Hp", "-o", "value", "guid", name); got != replacement {
		t.Fatalf("discard modified the replacement zvol: got %s, want %s", got, replacement)
	}
	run("zfs", "destroy", name)
	run("zfs", "rename", kept, name)
	ordinary, err := storage.CreateVMVolume(ctx, id, poolGUID, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reserve(input); !errors.Is(err, storage.ErrVMVolumeChanged) {
		t.Fatalf("reservation reused an ordinary VM disk: %v", err)
	}
	if err := discard(prepare); err != nil {
		t.Fatal(err)
	}
	if err := discard(prepare); err != nil {
		t.Fatalf("discard could not replay after cleanup: %v", err)
	}
	if err := checkNoLiveMigrationDiskReservation(definitions, id); err != nil {
		t.Fatalf("a discarded reservation still blocks preparation: %v", err)
	}
	if volume, err := storage.ReadVMVolume(ctx, id, ordinary.Ref); err != nil || volume.Ref != ordinary.Ref {
		t.Fatalf("discard modified the ordinary disk: %+v, %v", volume, err)
	}
	if _, err := exec.CommandContext(ctx, "zfs", "list", "-Hp", name).CombinedOutput(); err == nil {
		t.Fatal("cancellation retained the incoming zvol")
	}
	t.Run("adopt-open-volume", func(t *testing.T) {
		testNativeAdoptIncomingVolume(t, ctx, pool, poolGUID)
	})
}

func testNativeAdoptIncomingVolume(t *testing.T, ctx context.Context, pool, poolGUID string) {
	t.Helper()
	const size = 1 << 30
	disk := storage.IncomingVMVolume{VMID: NewID(), Operation: NewID(), PoolGUID: poolGUID, SizeBytes: size,
		Constraints: storage.VMStorageConstraints{Media: storage.VMStorageAny}}
	reserved, err := disk.Reserve(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	pinned, err := disk.OpenDevice(ctx, reserved.Ref.VolumeGUID)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	sample := bytes.Repeat([]byte{0xac, 0x37, 0xd8, 0x51}, 1024)
	if _, err := pinned.WriteAt(sample, 0); err != nil {
		t.Fatal(err)
	}
	if err := pinned.Sync(); err != nil {
		t.Fatal(err)
	}
	ordinary, err := storage.CreateVMVolume(ctx, disk.VMID, poolGUID, size)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := disk.Adopt(ctx, reserved.Ref.VolumeGUID); !errors.Is(err, storage.ErrVMVolumeChanged) {
		t.Fatalf("adoption accepted an occupied destination: %v", err)
	}
	if _, err := storage.ReadVMVolume(ctx, disk.VMID, ordinary.Ref); err != nil {
		t.Fatalf("adoption changed the existing volume: %v", err)
	}
	if err := storage.DestroyVMVolume(ctx, disk.VMID, ordinary.Ref); err != nil {
		t.Fatal(err)
	}
	if _, err := disk.Adopt(ctx, ordinary.Ref.VolumeGUID); !errors.Is(err, storage.ErrVMVolumeChanged) {
		t.Fatalf("adoption accepted another GUID: %v", err)
	}
	adopted, err := disk.Adopt(ctx, reserved.Ref.VolumeGUID)
	if err != nil || adopted.Ref != reserved.Ref || adopted.Dataset != pool+"/bbhyper-vm-"+disk.VMID {
		t.Fatalf("did not adopt the pinned zvol: %+v, %v", adopted, err)
	}
	if replay, err := disk.Adopt(ctx, reserved.Ref.VolumeGUID); err != nil || replay.Ref != adopted.Ref || replay.Dataset != adopted.Dataset {
		t.Fatalf("adoption did not recover its result: %+v, %v", replay, err)
	}
	if err := disk.Discard(ctx, reserved.Ref.VolumeGUID); err != nil {
		t.Fatal(err)
	}
	reopened, err := storage.OpenVMVolumeDevice(ctx, disk.VMID, adopted.Ref, size)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	later := bytes.Repeat([]byte{0x5a}, len(sample))
	if _, err := pinned.WriteAt(later, int64(len(sample))); err != nil {
		t.Fatalf("the old descriptor stopped referring to the adopted disk: %v", err)
	}
	if err := pinned.Sync(); err != nil {
		t.Fatal(err)
	}
	actual := make([]byte, len(sample)+len(later))
	if _, err := reopened.ReadAt(actual, 0); err != nil || !bytes.Equal(actual[:len(sample)], sample) ||
		!bytes.Equal(actual[len(sample):], later) {
		t.Fatalf("the VM could not reopen the same disk data: %v", err)
	}
}
