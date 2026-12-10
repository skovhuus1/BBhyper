package compute

import (
	"context"
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
)

type dataBackupCheckpoint struct {
	id        string
	fileIndex int
	source    openDiskImport
	image     diskImage
	identity  string
	entry     backup.File
	metadata  backup.ChunkedDataDisk
}

func writeChunkedDataDisks(ctx context.Context, stage *backup.Stage, source *backupSource, base *backup.Point, prefix string) ([]dataBackupCheckpoint, error) {
	disks := make(map[string]VMDataDisk)
	for _, disk := range source.vm.DataDisks {
		if disk != (VMDataDisk{}) {
			disks[disk.fileName()] = disk
		}
	}
	var checkpoints []dataBackupCheckpoint
	for index, file := range source.files {
		disk, data := disks[file.name]
		if !data {
			continue
		}
		open := diskConverterInput(file.file, file.info)
		image, err := inspectBackupQCOW2(ctx, open)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil || len(image.Snapshots) != 0 {
			// A file-level copy keeps snapshots and their original QCOW2 metadata.
			continue
		}
		if image.VirtualSize != disk.SizeGiB<<30 {
			return nil, ErrBackupSourceChanged
		}
		checkpoint := dataBackupCheckpoint{id: disk.ID, fileIndex: index, source: open, image: image,
			identity: backupCheckpointIdentity(open, source.vm.ID, disk.ID),
			metadata: backup.ChunkedDataDisk{VirtualBytes: image.VirtualSize}}
		if base != nil && checkpoint.identity != "" {
			metadata, exists := base.Manifest.ChunkedDataDisks[disk.ID]
			bitmap := prefix + base.Manifest.ID
			if exists && metadata.VirtualBytes == image.VirtualSize &&
				metadata.SourceIdentity == checkpoint.identity && hasBackupBitmap(image, bitmap) {
				err := checkpoint.write(ctx, stage, source.vm.ID, base, bitmap)
				if err == nil {
					checkpoints = append(checkpoints, checkpoint)
					continue
				}
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				fmt.Fprintln(os.Stderr, "could not reuse data disk bitmap, taking a full backup:", err)
			}
		}
		if err := checkpoint.write(ctx, stage, source.vm.ID, nil, ""); err != nil {
			if errors.Is(err, errBackupChunkedUnavailable) && ctx.Err() == nil {
				continue
			}
			return nil, err
		}
		checkpoints = append(checkpoints, checkpoint)
	}
	return checkpoints, nil
}

func backupViewReader(ctx context.Context, view *backupDiskView, capacity uint64, bitmap string) (*backupNBDReader, []backup.DiskRange, error) {
	var changed []backup.DiskRange
	if bitmap != "" {
		var err error
		changed, err = view.ranges(bitmap, capacity)
		if err != nil {
			return nil, nil, err
		}
	}
	reader, err := openBackupNBD(ctx, view.socket, capacity)
	return reader, changed, err
}

func (c *dataBackupCheckpoint) write(ctx context.Context, stage *backup.Stage, vmID string, base *backup.Point, bitmap string) error {
	view, err := openBackupDiskView(ctx, c.source, bitmap)
	if err != nil {
		return errors.Join(errBackupChunkedUnavailable, err)
	}
	defer view.Close()
	reader, changed, err := backupViewReader(ctx, view, c.metadata.VirtualBytes, bitmap)
	if err != nil {
		return errors.Join(errBackupChunkedUnavailable, err)
	}
	defer reader.Close()
	entry, stored, err := stage.WriteChunkedDataDisk(ctx, vmID, c.id, c.metadata.VirtualBytes, reader, base, changed)
	if err != nil {
		return err
	}
	c.entry = entry
	c.metadata.ChunkedDisk = backup.ChunkedDisk{StoredBytes: stored, Mode: backup.FullDiskBackup}
	if base != nil {
		c.metadata.Mode, c.metadata.BasePointID = backup.IncrementalDiskBackup, base.Manifest.ID
	}
	return nil
}

func (c dataBackupCheckpoint) arm(ctx context.Context, source *backupSource, bitmap string) (backup.ChunkedDataDisk, error) {
	if err := armBackupBitmap(ctx, c.source, c.image, bitmap); err == nil {
		identity, err := armBackupCheckpointIdentity(c.source, source.vm.ID, c.id, c.identity)
		if err != nil {
			fmt.Fprintln(os.Stderr, "could not record data disk checkpoint identity:", err)
		}
		c.metadata.SourceIdentity = identity
	} else {
		fmt.Fprintln(os.Stderr, "could not arm data disk backup bitmap:", err)
	}
	var current unix.Stat_t
	if err := unix.Fstat(int(c.source.file.Fd()), &current); err != nil {
		return backup.ChunkedDataDisk{}, err
	}
	if current.Dev != c.source.info.Dev || current.Ino != c.source.info.Ino {
		return backup.ChunkedDataDisk{}, ErrBackupSourceChanged
	}
	// Arm changes QCOW2 metadata. Compare the updated stamp against a newly
	// opened and identity-checked source before sealing the point.
	source.files[c.fileIndex].info = current
	return c.metadata, nil
}
