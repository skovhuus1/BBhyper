//go:build linux

package compute

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestNativeLocalVMDataDiskTransfer(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_MOUNTED_DATA_DISKS") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root and QEMU tools on a disposable Linux node")
	}
	dir, state := t.TempDir(), t.TempDir()
	ctx := t.Context()
	source := Definition{Version: Version, ID: NewID(), Name: "Local transfer source", VCPUs: 1, MemoryMiB: 384, DiskGiB: 1}
	target := source
	target.ID, target.Name = NewID(), "Local transfer destination"
	disk := VMDataDisk{ID: NewID(), Slot: 1, SizeGiB: 1, Disconnected: true}
	source.DataDiskController, source.DataDisks[0] = true, disk
	source.setDataDiskConnectionVersion()
	sourceState, err := vmDataDiskStateDirectory(state, source.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	targetState, err := vmDataDiskStateDirectory(state, target.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	const recipientUID, recipientGID = 65121, 65122
	if err := os.Chown(targetState, recipientUID, recipientGID); err != nil {
		t.Fatal(err)
	}
	if err := provisionVMDataDisk(ctx, sourceState, disk); err != nil {
		t.Fatal(err)
	}
	from, to := filepath.Join(sourceState, disk.fileName()), filepath.Join(targetState, disk.fileName())
	original, err := os.Stat(from)
	if err != nil {
		t.Fatal(err)
	}
	for _, machine := range []Definition{source, target} {
		if err := Save(dir, machine); err != nil {
			t.Fatal(err)
		}
	}
	spec := VMDataDiskTransferSpec{
		VMDataDiskTransfer: VMDataDiskTransfer{SourceVMID: source.ID, SourceRevision: source.Revision(), DiskID: disk.ID},
		TargetVMID:         target.ID, TargetRevision: target.Revision(), OperationID: NewID(),
	}
	stopped := func(context.Context, string) (string, error) { return "stopped", nil }
	if err := WithDefinitionLock(ctx, dir, true, func() error {
		_, err := transferVMDataDisk(ctx, dir, state, spec, stopped)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var owner unix.Stat_t
	if err := unix.Stat(to, &owner); err != nil || owner.Uid != recipientUID || owner.Gid != recipientGID {
		t.Fatalf("local image did not acquire the new state directory owner: %+v %v", owner, err)
	}
	current, err := os.Stat(to)
	if err != nil || !os.SameFile(original, current) {
		t.Fatalf("the destination did not retain the original inode: %v", err)
	}
	if _, err := os.Stat(from); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the source image was left behind: %v", err)
	}
	saved, err := Load(dir, target.ID)
	disk.Disconnected = false
	if err != nil || saved.DataDisks[0] != disk || !saved.DataDiskController {
		t.Fatalf("the destination assignment was not saved: %v", err)
	}
	if err := WithDefinitionLock(ctx, dir, true, func() error {
		disconnected, err := SetVMDataDiskConnection(ctx, dir, state, saved, disk.ID, NewID(), "stopped", false)
		if err != nil {
			return err
		}
		removal := VMDataDiskRemovalSpec{
			VMDataDiskRemoval: VMDataDiskRemoval{DiskID: disk.ID, ConfirmName: disconnected.Name},
			VMID:              disconnected.ID, Revision: disconnected.Revision(), OperationID: NewID(),
		}
		_, err = removeVMDataDisk(ctx, dir, state, removal, stopped)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(to); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the local disk remained at the destination: %v", err)
	}
	if final, err := Load(dir, target.ID); err != nil || final.DataDisks != (VMDataDisks{}) {
		t.Fatalf("the local slot was not released: %v", err)
	}
}
