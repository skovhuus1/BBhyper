package compute

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"virtualization-platform/backup-engine"
)

var errBackupChunkedUnavailable = errors.New("chunked backup requires a local QCOW2 disk and the QEMU backup tools")

func backupCBTAvailable() bool {
	return runtimeFile(backupBitmapTool) == nil && runtimeFile(guestFilesystemNBD) == nil && runtimeFile(diskConverter) == nil
}

func backupChunkedVM(ctx context.Context, repository *backup.Repository, stage *backup.Stage, vmID, id, definitions, state, expected string) (backup.RecoveryPoint, error) {
	var source *backupSource
	if err := WithDefinitionLock(ctx, definitions, false, func() error {
		var err error
		source, err = captureBackupSource(ctx, definitions, state, vmID, nil)
		return err
	}); err != nil {
		return backup.RecoveryPoint{}, err
	}
	defer source.close()
	if expected != "" && expected != source.vm.Revision() {
		return backup.RecoveryPoint{}, ErrBackupSourceChanged
	}
	if source.disk.driver != "qcow2" {
		return backup.RecoveryPoint{}, errBackupChunkedUnavailable
	}
	image, err := inspectBackupQCOW2(ctx, source.disk)
	if err != nil {
		if ctx.Err() != nil {
			return backup.RecoveryPoint{}, ctx.Err()
		}
		return backup.RecoveryPoint{}, errors.Join(errBackupChunkedUnavailable, err)
	}
	capacity := source.vm.SystemDiskBytes()
	if image.VirtualSize != capacity {
		return backup.RecoveryPoint{}, ErrBackupSourceChanged
	}
	namespace, err := repository.CheckpointNamespace()
	if err != nil {
		return backup.RecoveryPoint{}, err
	}
	prefix := "bbh-cbt-" + namespace + "-"
	currentBitmap := prefix + id
	sourceIdentity := backupDiskIdentity(source.disk)

	diskEntry, baseID, err := writeChunkedSystemDisk(ctx, repository, stage, source, image, prefix, sourceIdentity)
	if err != nil {
		return backup.RecoveryPoint{}, err
	}
	files, err := copyBackupState(ctx, stage, source, diskEntry)
	if err != nil {
		return backup.RecoveryPoint{}, err
	}
	metadata, err := json.Marshal(source.vm)
	if err != nil {
		return backup.RecoveryPoint{}, err
	}
	info := &backup.ChunkedDisk{Mode: backup.FullDiskBackup, StoredBytes: stage.ChunkedDiskStoredBytes()}
	if baseID != "" {
		info.Mode, info.BasePointID = backup.IncrementalDiskBackup, baseID
	}
	manifest := backup.Manifest{
		Version: backup.ChunkedVersion, ID: id, VMID: vmID, Definition: metadata,
		VirtualBytes: capacity, Files: files, ChunkedDisk: info,
	}
	var point backup.RecoveryPoint
	err = WithDefinitionLock(ctx, definitions, true, func() error {
		var err error
		point, err = publishChunkedBackup(ctx, stage, source, image, prefix, currentBitmap, sourceIdentity, definitions, state, manifest)
		return err
	})
	return point, err
}

func publishChunkedBackup(ctx context.Context, stage *backup.Stage, source *backupSource, image diskImage,
	prefix, bitmap, sourceIdentity, definitions, state string, manifest backup.Manifest) (backup.RecoveryPoint, error) {
	stable, err := captureBackupSource(ctx, definitions, state, source.vm.ID, source)
	if err != nil {
		return backup.RecoveryPoint{}, err
	}
	same := source.matches(stable)
	stable.close()
	if !same {
		return backup.RecoveryPoint{}, ErrBackupSourceChanged
	}
	// Arm the new bitmap before publication while writes are still excluded.
	// A crash can leave an orphan bitmap, but never a published point whose
	// bitmap starts later than the captured disk data.
	checkpointErr := armBackupBitmap(ctx, source.disk, image, bitmap)
	if checkpointErr == nil {
		manifest.ChunkedDisk.SourceIdentity = sourceIdentity
	} else {
		fmt.Fprintln(os.Stderr, "could not arm backup bitmap:", checkpointErr)
	}
	if err := ctx.Err(); err != nil {
		return backup.RecoveryPoint{}, err
	}
	current, err := captureBackupSource(ctx, definitions, state, source.vm.ID, source)
	if err != nil {
		return backup.RecoveryPoint{}, err
	}
	same = source.matchesVMState(current) && backupDiskIdentity(current.disk) == sourceIdentity
	current.close()
	if !same {
		return backup.RecoveryPoint{}, ErrBackupSourceChanged
	}
	manifest.CreatedAt = time.Now().UTC()
	point, err := stage.Seal(manifest)
	if err != nil {
		return backup.RecoveryPoint{}, err
	}
	if err := stage.Publish(); err != nil {
		return backup.RecoveryPoint{}, err
	}
	if manifest.ChunkedDisk.SourceIdentity != "" {
		retireBackupBitmaps(ctx, source.disk, image, prefix, bitmap)
	}
	return point, nil
}

func backupDiskIdentity(disk openDiskImport) string {
	return fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%d:%d", disk.info.Dev, disk.info.Ino)))
}

func inspectBackupQCOW2(ctx context.Context, disk openDiskImport) (diskImage, error) {
	sandbox := diskToolSandbox{credential: backupDiskOwner(disk)}
	return sandbox.inspectDisk(ctx, []*os.File{disk.file}, "qcow2", importSource, importSource, true)
}

func writeChunkedSystemDisk(ctx context.Context, repository *backup.Repository, stage *backup.Stage, source *backupSource,
	image diskImage, prefix, sourceIdentity string) (backup.File, string, error) {
	base := findBackupBitmapBase(repository, source.vm, image, prefix, sourceIdentity)
	if base != nil {
		defer base.Close()
		entry, err := writeSystemDiskView(ctx, stage, source, base, prefix+base.Manifest.ID)
		if err == nil {
			return entry, base.Manifest.ID, nil
		}
		if ctx.Err() != nil {
			return backup.File{}, "", ctx.Err()
		}
		fmt.Fprintln(os.Stderr, "could not reuse backup bitmap, taking a full backup:", err)
	}
	entry, err := writeSystemDiskView(ctx, stage, source, nil, "")
	return entry, "", err
}

func findBackupBitmapBase(repository *backup.Repository, vm Definition, image diskImage, prefix, sourceIdentity string) *backup.Point {
	points, err := repository.List()
	if err != nil {
		return nil
	}
	for _, recovery := range points {
		m := recovery.Manifest
		if m.VMID != vm.ID {
			continue
		}
		if m.Version != backup.ChunkedVersion || m.VirtualBytes != vm.SystemDiskBytes() || m.ChunkedDisk == nil ||
			m.ChunkedDisk.SourceIdentity != sourceIdentity || !hasBackupBitmap(image, prefix+m.ID) {
			return nil
		}
		point, err := repository.OpenPoint(m.ID)
		if err != nil {
			return nil
		}
		return point
	}
	return nil
}

func hasBackupBitmap(image diskImage, name string) bool {
	for _, bitmap := range image.FormatSpecific.Data.Bitmaps {
		if bitmap.Name == name {
			return bitmap.usable()
		}
	}
	return false
}

func writeSystemDiskView(ctx context.Context, stage *backup.Stage, source *backupSource, base *backup.Point, bitmap string) (backup.File, error) {
	view, err := openBackupDiskView(ctx, source.disk, bitmap)
	if err != nil {
		if base == nil && ctx.Err() == nil {
			return backup.File{}, errors.Join(errBackupChunkedUnavailable, err)
		}
		return backup.File{}, err
	}
	defer view.Close()
	capacity := source.vm.SystemDiskBytes()
	var changed []backup.DiskRange
	if base != nil {
		changed, err = view.ranges(bitmap, capacity)
		if err != nil {
			return backup.File{}, err
		}
	}
	reader, err := openBackupNBD(ctx, view.socket, capacity)
	if err != nil {
		return backup.File{}, err
	}
	defer reader.Close()
	return stage.WriteChunkedDisk(ctx, source.vm.ID, capacity, reader, base, changed)
}

func armBackupBitmap(ctx context.Context, disk openDiskImport, image diskImage, name string) error {
	sandbox := diskToolSandbox{credential: backupDiskOwner(disk)}
	for _, bitmap := range image.FormatSpecific.Data.Bitmaps {
		if bitmap.Name == name {
			if _, err := sandbox.image(ctx, []*os.File{disk.file}, "bitmap", "--remove", "-f", "qcow2", importSource, name); err != nil {
				return err
			}
			break
		}
	}
	if _, err := sandbox.image(ctx, []*os.File{disk.file}, "bitmap", "--add", "--enable",
		"-g", strconv.FormatUint(backupBitmapGranularity, 10), "-f", "qcow2", importSource, name); err != nil {
		return err
	}
	current, err := inspectBackupQCOW2(ctx, disk)
	if err != nil {
		return err
	}
	if !hasBackupBitmap(current, name) || current.VirtualSize != image.VirtualSize {
		return errors.New("QEMU did not confirm the persistent backup bitmap")
	}
	return nil
}

func retireBackupBitmaps(ctx context.Context, disk openDiskImport, old diskImage, prefix, keep string) {
	sandbox := diskToolSandbox{credential: backupDiskOwner(disk)}
	for _, bitmap := range old.FormatSpecific.Data.Bitmaps {
		id, owned := strings.CutPrefix(bitmap.Name, prefix)
		if !owned || !backup.ValidID(id) || bitmap.Name == keep {
			continue
		}
		if _, err := sandbox.image(ctx, []*os.File{disk.file}, "bitmap", "--remove", "-f", "qcow2", importSource, bitmap.Name); err != nil {
			fmt.Fprintln(os.Stderr, "could not retire previous backup bitmap:", err)
			return
		}
	}
}
