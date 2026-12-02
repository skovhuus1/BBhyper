package compute

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func previewXVA(ctx context.Context, path string) (DiskImportSource, error) {
	file, info, err := openXVASource(path, true)
	if err != nil {
		return DiskImportSource{}, err
	}
	defer file.Close()
	archive, err := openXVAArchive(ctx, io.NewSectionReader(file, 0, info.Size))
	if err != nil {
		return DiskImportSource{}, err
	}
	defer archive.close()
	revision := importDiskRevision(info)
	if err := checkXVARevision(file, revision); err != nil {
		return DiskImportSource{}, err
	}
	source := DiskImportSource{Name: filepath.Base(path), Revision: revision, VirtualBytes: archive.plan.capacity,
		Suggested: archive.plan.suggested}
	if !source.Valid() {
		return DiskImportSource{}, ErrImportPackage
	}
	return source, nil
}

func convertXVA(ctx context.Context, origin diskImportOrigin, target string) (DiskConversion, error) {
	file, info, err := openXVASource(origin.Path, origin.Revision != "")
	if err != nil {
		return DiskConversion{}, err
	}
	defer file.Close()
	revision := importDiskRevision(info)
	if origin.Revision != "" && revision != origin.Revision {
		return DiskConversion{}, ErrImportChanged
	}
	archive, err := openXVAArchive(ctx, io.NewSectionReader(file, 0, info.Size))
	if err != nil {
		return DiskConversion{}, err
	}
	defer archive.close()
	capacity := archive.plan.capacity
	if origin.Revision != "" && capacity != origin.VirtualBytes {
		return DiskConversion{}, ErrImportChanged
	}

	fd, err := unix.Open(filepath.Dir(target), unix.O_TMPFILE|unix.O_RDWR|unix.O_CLOEXEC, 0600)
	if err != nil {
		return DiskConversion{}, fmt.Errorf("stage XVA disk on the destination filesystem: %w", err)
	}
	raw := os.NewFile(uintptr(fd), "unpublished XVA disk")
	defer raw.Close()
	if err := raw.Truncate(int64(capacity)); err != nil {
		return DiskConversion{}, err
	}
	if err := archive.extract(ctx, raw); err != nil {
		return DiskConversion{}, err
	}
	if err := checkXVARevision(file, revision); err != nil {
		return DiskConversion{}, err
	}
	var rawInfo unix.Stat_t
	if err := unix.Fstat(fd, &rawInfo); err != nil {
		return DiskConversion{}, err
	}
	disk := openDiskImport{file: raw, info: rawInfo, format: "raw", driver: "raw", argument: importSource,
		extent: importSource, size: int64(capacity)}
	result, err := convertOpenDisk(ctx, disk, capacity, target)
	if err != nil {
		return DiskConversion{}, err
	}
	if err := checkXVARevision(file, revision); err != nil {
		return DiskConversion{}, err
	}
	result.PackageFormat = "xva"
	return result, nil
}

func openXVASource(path string, trusted bool) (*os.File, unix.Stat_t, error) {
	file, info, err := openImportDisk(path)
	if err == nil && trusted && (info.Uid != 0 || info.Mode&0022 != 0) {
		file.Close()
		return nil, unix.Stat_t{}, ErrImportSource
	}
	return file, info, err
}

func checkXVARevision(file *os.File, revision string) error {
	var info unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &info); err != nil {
		return err
	}
	if importDiskRevision(info) != revision {
		return ErrImportChanged
	}
	return nil
}
