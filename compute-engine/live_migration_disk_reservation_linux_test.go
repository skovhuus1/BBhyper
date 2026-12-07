//go:build linux

package compute

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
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
	// udev can briefly hold the replacement zvol open. Retry removal only
	// while the disposable volume still has the recorded replacement GUID.
	for attempt := 0; ; attempt++ {
		if got := run("zfs", "get", "-Hp", "-o", "value", "guid", name); got != replacement {
			t.Fatalf("replacement zvol identity changed before cleanup: %s", got)
		}
		out, err := exec.CommandContext(ctx, "zfs", "destroy", name).CombinedOutput()
		if err == nil {
			break
		}
		if attempt == 10 || !strings.Contains(string(out), "dataset is busy") {
			t.Fatalf("remove replacement zvol: %v: %s", err, out)
		}
		time.Sleep(250 * time.Millisecond)
	}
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
	t.Run("fence-after-disk-confirmation", func(t *testing.T) {
		testDiskFenceAuthorization(t, receipt, input.Target.CPU)
	})
}

func testDiskFenceAuthorization(t *testing.T, receipt LiveMigrationDiskReservation, cpu LiveMigrationCPU) {
	t.Helper()
	journal := t.TempDir()
	source := LiveMigrationVMRequest{Handoff: receipt.Preparation.Handoff, DefinitionRevision: receipt.Preparation.DefinitionRevision,
		Invocation: strings.Repeat("a", 32)}
	destination := source
	destination.Invocation, destination.CPU, destination.DestinationDisk = strings.Repeat("b", 32), cpu, receipt.Destination
	signer, receiver := newMigrationTLSFixture(t, source, destination)
	senderCert, receiverCert, err := SignLiveMigrationTLS(signer.Request(), receiver.Request())
	if err != nil {
		t.Fatal(err)
	}
	sourceIP, targetIP := netip.MustParseAddr("192.0.2.31"), netip.MustParseAddr("192.0.2.32")
	plan := LiveMigrationPeerPlan{Source: sourceIP, Destination: targetIP,
		Network: LiveMigrationNetwork{
			Source:      LiveMigrationNetworkEndpoint{Address: sourceIP, Interface: "migrate0", MTU: 1500},
			Destination: LiveMigrationNetworkEndpoint{Address: targetIP, Interface: "migrate0", MTU: 1500},
		},
		Stream: LiveMigrationStream{Local: source, Peer: destination, TLS: senderCert, PeerCertificate: receiverCert.Certificate},
	}
	proof, err := receiver.SignDiskFinalization(LiveMigrationDiskFinalization{Destination: destination, Binding: plan.Binding()})
	if err != nil {
		t.Fatal(err)
	}
	fence := LiveMigrationDiskFence{Plan: plan, Proof: proof}
	sourceName := liveMigrationDiskSourceName(source.Handoff.ID)
	mirror := liveMigrationDiskSourceRecord{Source: source, Confirmed: true,
		Offer: LiveMigrationDiskOffer{Address: netip.AddrPortFrom(targetIP, 12000), Binding: plan.Binding()}}
	if err := writePrivateJobRecord(journal, sourceName, mirror); err != nil {
		t.Fatal(err)
	}
	if err := authorizeLiveMigrationDiskFence(journal, fence); !errors.Is(err, cluster.ErrLiveMigrationNotReady) {
		t.Fatalf("the source could retire before it recorded the disk seal: %v", err)
	}
	mirror.SealState = liveMigrationDiskSealed
	if err := savePrivateJobRecord(journal, sourceName, mirror, true); err != nil {
		t.Fatal(err)
	}
	forged := fence
	forged.Proof.Signature = bytes.Clone(proof.Signature)
	forged.Proof.Signature[len(proof.Signature)-1] ^= 0x80
	if err := authorizeLiveMigrationDiskFence(journal, forged); !errors.Is(err, cluster.ErrLiveMigrationNotReady) {
		t.Fatalf("the source accepted a forged disk confirmation: %v", err)
	}
	if err := authorizeLiveMigrationDiskFence(journal, fence); err != nil {
		t.Fatal(err)
	}
	if err := removeLiveMigrationSourceMirrorRecord(journal, source.Handoff.ID); err != nil {
		t.Fatal(err)
	}
	if err := authorizeLiveMigrationDiskFence(journal, fence); err != nil {
		t.Fatalf("a lost retirement response could not be replayed after mirror cleanup: %v", err)
	}
	if err := authorizeLiveMigrationDiskFence(journal, forged); !errors.Is(err, cluster.ErrOwnershipConflict) {
		t.Fatalf("retirement replay accepted a different confirmation: %v", err)
	}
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
	adopted := testNativeAdoptMigrationDefinition(t, ctx, disk, reserved.Ref)
	if err := disk.Discard(ctx, reserved.Ref.VolumeGUID); err != nil {
		t.Fatal(err)
	}
	volume, err := storage.ReadVMVolume(ctx, adopted.ID, adopted.ZFSVolume)
	if err != nil || volume.Dataset != pool+"/bbhyper-vm-"+disk.VMID {
		t.Fatalf("the definition does not use the normal VM dataset: %+v, %v", volume, err)
	}
	link := filepath.Join("/dev/zvol", volume.Dataset)
	if info, err := os.Lstat(link); err == nil {
		if info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("the disposable zvol alias is not a symlink: %s", link)
		}
		target, err := os.Readlink(link)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := os.Symlink(target, link); err != nil && !errors.Is(err, os.ErrExist) {
				t.Errorf("restore the disposable zvol alias: %v", err)
			}
		}()
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}

	reopened, err := storage.OpenVMVolumeDevice(ctx, disk.VMID, adopted.ZFSVolume, size)
	if err != nil {
		t.Fatalf("open the adopted disk without a udev alias: %v", err)
	}
	defer reopened.Close()
	t.Log("BBHYPER_ADOPTED_ZVOL_WITHOUT_ALIAS_OK")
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

func testNativeAdoptMigrationDefinition(t *testing.T, ctx context.Context, disk storage.IncomingVMVolume, reserved storage.VMVolumeRef) Definition {
	t.Helper()
	journal := t.TempDir()
	vm := cluster.VM{ClusterID: NewID(), ID: disk.VMID}
	previous := cluster.Claim{VM: vm, Owner: cluster.NodeBoot{NodeID: NewID(), BootID: NewID()}, Generation: 1}
	claim := cluster.Claim{VM: vm, Owner: cluster.NodeBoot{NodeID: NewID(), BootID: NewID()}, Generation: 2}
	move := cluster.Handoff{ID: disk.Operation, Previous: previous, Destination: claim.Owner, LiveMigration: true}
	source := Definition{Version: ClusterVersion, ID: disk.VMID, Name: "Disposable migration guest", VCPUs: 1, MemoryMiB: 192, DiskGiB: 1,
		ZFSVolume: storage.VMVolumeRef{PoolGUID: "1", VolumeGUID: "2"}, Ownership: previous}
	source.StorageMove = StorageMoveReceipt{OperationID: NewID(), PreviousRevision: strings.Repeat("d", 64),
		Source: storage.VMVolumeRef{PoolGUID: "5", VolumeGUID: "6"}, Destination: source.ZFSVolume,
		CheckpointGUID: "7", SourceReleased: true}
	if err := Save(journal, source); err != nil {
		t.Fatal(err)
	}
	preparation := LiveMigrationPreparation{Handoff: move, DefinitionRevision: source.Revision()}
	request := LiveMigrationVMRequest{Handoff: move, DefinitionRevision: preparation.DefinitionRevision,
		Invocation: strings.Repeat("c", 32), DestinationDisk: reserved}
	reservation := liveMigrationDiskRecord{Preparation: preparation, Source: source.ZFSVolume,
		PoolGUID: reserved.PoolGUID, SizeBytes: disk.SizeBytes, Constraints: disk.Constraints, VolumeGUID: reserved.VolumeGUID}
	if err := writePrivateJobRecord(journal, liveMigrationDiskRecordName(disk.VMID), reservation); err != nil {
		t.Fatal(err)
	}
	if _, err := planLiveMigrationDiskAdoption(journal, source, request, claim); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the destination could adopt a disk without local finalization: %v", err)
	}
	receiver, err := NewLiveMigrationTLSIdentity(request, true)
	if err != nil {
		t.Fatal(err)
	}
	proof, err := receiver.SignDiskFinalization(LiveMigrationDiskFinalization{Destination: request, Binding: strings.Repeat("a", 64)})
	if err != nil {
		t.Fatal(err)
	}
	if err := writePrivateJobRecord(journal, liveMigrationDiskFinalizationName(move.ID), proof); err != nil {
		t.Fatal(err)
	}
	if _, err := planLiveMigrationDiskAdoption(journal, source, request, previous); !errors.Is(err, ErrLiveMigrationDestination) {
		t.Fatalf("the original owner could activate the receiving dataset: %v", err)
	}
	adoption, err := planLiveMigrationDiskAdoption(journal, source, request, claim)
	if err != nil {
		t.Fatal(err)
	}
	// Lose the rename response before the definition update.
	if err := writePrivateJobRecord(journal, liveMigrationDiskAdoptionName(move.ID), adoption.Record); err != nil {
		t.Fatal(err)
	}
	if _, err := disk.Adopt(ctx, reserved.VolumeGUID); err != nil {
		t.Fatal(err)
	}
	if err := adoption.commit(ctx, journal, source, func(string) {}); err != nil {
		t.Fatal(err)
	}
	current, err := Load(journal, source.ID)
	if err != nil || current.Ownership != claim || current.ZFSVolume != reserved || current.StorageMove != (StorageMoveReceipt{}) {
		t.Fatalf("the activated definition has the wrong ownership or volume: %+v, %v", current, err)
	}
	if err := adoption.removeReservation(journal); err != nil {
		t.Fatal(err)
	}
	replay, err := planLiveMigrationDiskAdoption(journal, current, request, claim)
	if err != nil || replay.Source.Revision() != preparation.DefinitionRevision || replay.Target.Revision() != current.Revision() {
		t.Fatalf("the adoption record did not reconstruct the exact definitions: %+v, %v", replay, err)
	}
	return current
}
