package compute

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/network-engine"
)

// A disk-only generation cannot roll back independent, mounted or shared disks.
func canReplaceSnapshot(vm Definition) bool {
	return !vm.Protection.Delete && !vm.Clustered() && !vm.UbuntuAutoinstall &&
		vm.SystemDiskStorageID == "" && !vm.ZFSVolume.Valid() && vm.DataDisks == (VMDataDisks{})
}

// Retain the current definition (including all adapter identities). Apply the
// internal generation only to a private copy. The existing replacement journal
// commits firmware, disk and receipt together and reconciles interrupted swaps.
func replaceFromSnapshot(ctx context.Context, req FilesystemSnapshotRestoreRequest, identity string, report func(SnapshotRestoreProgress)) (Definition, error) {
	var vm Definition
	err := WithDefinitionLock(ctx, DefinitionsDir, false, func() error {
		var err error
		vm, err = Load(DefinitionsDir, req.VMID)
		return err
	})
	if err != nil {
		return Definition{}, err
	}
	if report == nil {
		report = func(SnapshotRestoreProgress) {}
	}
	directory := filepath.Join(guestFilesystemJobs, req.SourceVMID)
	var revision string
	var captured guestFilesystemState
	var before []blockSnapshot
	// Re-read the same stopped source at the publication boundary. This also
	// rejects a VM that started, wrote to the disk, and stopped during copying.
	check := func(ctx context.Context, current Definition, state string, power func(context.Context, string) (string, error)) error {
		if !canReplaceSnapshot(current) || current.ID != req.SourceVMID || vm.Revision() != req.SourceRevision {
			return errFilesystemRestoreUnsupported
		}
		if err := CheckVMOwnership(ctx, current); err != nil {
			return err
		}
		return checkReplacementTarget(ctx, current, state, power, func(ctx context.Context, disk openDiskImport, capacity uint64) error {
			receipt, err := readFilesystemCaptureReceipt(directory, req.GenerationID)
			if err != nil {
				return errors.Join(errFilesystemRestoreGeneration, err)
			}
			history, err := readQCOW2SnapshotTable(ctx, disk.file, disk.info.Size, capacity)
			if err != nil {
				return err
			}
			found := 0
			for _, snap := range history {
				if snap.Name == receipt.Name && (receipt.ID == "" || receipt.ID == snap.ID) {
					found++
				}
			}
			if found != 1 {
				return errFilesystemRestoreGeneration
			}
			if revision != "" {
				if importDiskRevision(disk.info) != revision || !slices.Equal(history, before) {
					return ErrBackupSourceChanged
				}
				return nil
			}
			captured = guestFilesystemState{Definition: current}
			if receipt.ID != "" {
				captured, err = readGuestFilesystemState(directory, current.ID, req.GenerationID)
				if err != nil || captured.SnapshotID != receipt.ID {
					return errors.Join(errFilesystemRestoreGeneration, err)
				}
			} else if current.GuestFirmware.TPM2 {
				return errFilesystemRestoreUnsupported
			}
			if captured.Definition.GuestFirmware != current.GuestFirmware || !AvailableGuestFirmware().Supports(current.GuestFirmware) ||
				captured.Definition.SystemDiskBytes() != capacity {
				return errFilesystemRestoreUnsupported
			}
			revision = importDiskRevision(disk.info)
			before = history
			return nil
		})
	}
	build := func(stage string, current Definition, _ mountedDataTargets) (DiskConversion, error) {
		if err := restoreGuestFilesystemFirmware(ctx, directory, stage, captured); err != nil {
			return DiskConversion{}, err
		}
		layout, err := InspectVMState("/var/lib", current.ID)
		if err != nil {
			return DiskConversion{}, err
		}
		src, err := openColdSystemDisk(ctx, current, layout)
		if err != nil {
			return DiskConversion{}, err
		}
		defer src.file.Close()
		if importDiskRevision(src.info) != revision {
			return DiskConversion{}, ErrBackupSourceChanged
		}
		target, err := os.OpenFile(filepath.Join(stage, "disk.qcow2"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return DiskConversion{}, err
		}
		defer target.Close()
		report(SnapshotRestoreProgress{Stage: "copy"})
		if err := copySnapshotImage(ctx, src.file, target, src.info.Size, report); err != nil {
			return DiskConversion{}, err
		}
		report(SnapshotRestoreProgress{Stage: "verify"})
		// Never allow qemu-img write access to the original.
		sandbox := diskToolSandbox{}
		files := []*os.File{target}
		if _, err := sandbox.inspectDisk(ctx, files, "qcow2", importSource, importSource, true); err != nil {
			return DiskConversion{}, err
		}
		if _, err := sandbox.image(ctx, files, "snapshot", "-f", "qcow2", "-a", filesystemSnapshotName(req.GenerationID), importSource); err != nil {
			return DiskConversion{}, err
		}
		if _, err := sandbox.image(ctx, files, "check", "-f", "qcow2", importSource); err != nil {
			return DiskConversion{}, err
		}
		if err := target.Sync(); err != nil {
			return DiskConversion{}, err
		}
		info, err := target.Stat()
		if err != nil {
			return DiskConversion{}, err
		}
		history, err := readQCOW2SnapshotTable(ctx, target, info.Size(), current.SystemDiskBytes())
		if err != nil || !slices.Equal(history, before) {
			return DiskConversion{}, errors.Join(errFilesystemRestoreGeneration, err)
		}
		report(SnapshotRestoreProgress{Stage: "publish"})
		return DiskConversion{Format: "qcow2", SourceFormat: "qcow2", VirtualBytes: current.SystemDiskBytes()}, nil
	}
	return replaceVMChecked(ctx, vm, identity, req.SourceRevision, req.Name, DefinitionsDir, "/var/lib", network.GroupsDir, PowerState, build, check)
}

// Prefer a filesystem clone. The fallback keeps holes sparse and reports only
// completed source bytes, including zero extents deliberately skipped.
func copySnapshotImage(ctx context.Context, src, dst *os.File, size int64, report func(SnapshotRestoreProgress)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if size <= 0 {
		return io.ErrUnexpectedEOF
	}
	if unix.IoctlFileClone(int(dst.Fd()), int(src.Fd())) == nil {
		return nil
	}
	if err := dst.Truncate(0); err != nil {
		return err
	}
	if err := dst.Truncate(size); err != nil {
		return err
	}
	buf := make([]byte, 1<<20)
	zero := make([]byte, len(buf))
	var last time.Time
	for pos := int64(0); pos < size; {
		if err := ctx.Err(); err != nil {
			return err
		}
		chunk := buf[:min(int64(len(buf)), size-pos)]
		if _, err := src.ReadAt(chunk, pos); err != nil {
			return err
		}
		if !bytes.Equal(chunk, zero[:len(chunk)]) {
			if _, err := dst.WriteAt(chunk, pos); err != nil {
				return err
			}
		}
		pos += int64(len(chunk))
		if time.Since(last) >= time.Second {
			n := int(100 * float64(pos) / float64(size))
			report(SnapshotRestoreProgress{Stage: "copy", Percent: &n})
			last = time.Now()
		}
	}
	return nil
}
