package compute

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Keep large archives on the content filesystem already writable by both kinds
// of agent. The private subdirectory is outside the ISO library namespace.
const vmImportArchives = MediaDir + "/.vm-import"

func VMImportTransferReady() bool {
	return VMImportReady() && unix.Access(MediaDir, unix.W_OK) == nil
}

func VMImportArchiveOffset(id string) (int64, error) {
	source, err := remoteImportRequest(id)
	if err != nil {
		return 0, err
	}
	return archiveOffset(id, source.Artifact.Bytes)
}

func remoteImportRequest(id string) (VMImportExport, error) {
	if !ValidID(id) || !trustedImportDir(importJobs) {
		return VMImportExport{}, ErrImportSource
	}
	var spec VMImportSpec
	if err := readPrivateJobRecord(importJobs, id+".json", &spec); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return VMImportExport{}, ErrImportSource
		}
		return VMImportExport{}, err
	}
	if !spec.Valid(id) || spec.Source.Export.HostID == "" {
		return VMImportExport{}, ErrImportConflict
	}
	if _, err := os.Lstat(filepath.Join(importJobs, id+".result")); !errors.Is(err, os.ErrNotExist) {
		return VMImportExport{}, ErrImportConflict
	}
	return spec.Source.Export, nil
}

func archiveOffset(id string, size int64) (int64, error) {
	dir := filepath.Join(vmImportArchives, id)
	var offset int64
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if !trustedImportDir(vmImportArchives) || !trustedImportDir(dir) {
		return 0, ErrImportSource
	}
	if err := readPrivateJobRecord(dir, "offset.json", &offset); err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}
	if !ValidVMImportOffset(offset, size) {
		return 0, ErrImportChanged
	}
	return offset, nil
}

func AppendVMImportArchive(ctx context.Context, id string, offset int64, chunk []byte) (int64, error) {
	source, err := remoteImportRequest(id)
	if err != nil {
		return 0, err
	}
	size := source.Artifact.Bytes
	if !ValidVMImportOffset(offset, size) || offset >= size || int64(len(chunk)) != min(VMImportChunkBytes, size-offset) {
		return 0, ErrImportFormat
	}
	dir := filepath.Join(vmImportArchives, id)
	for _, path := range []string{vmImportArchives, dir} {
		if err := os.Mkdir(path, 0700); err == nil {
			if err := SyncDefinitions(filepath.Dir(path)); err != nil {
				return 0, err
			}
		} else if !errors.Is(err, os.ErrExist) {
			return 0, err
		}
		if !trustedImportDir(path) {
			return 0, ErrImportSource
		}
	}
	var committed int64
	err = WithDefinitionLock(ctx, dir, true, func() error {
		if _, err := remoteImportRequest(id); err != nil {
			return err
		}
		stored, err := archiveOffset(id, size)
		if err != nil {
			return err
		}
		if stored != offset {
			return ErrImportTransfer
		}
		fd, err := unix.Open(filepath.Join(dir, "archive.ova"), unix.O_RDWR|unix.O_CREAT|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
		if err != nil {
			return err
		}
		file := os.NewFile(uintptr(fd), "incoming VM archive")
		defer file.Close()
		var info unix.Stat_t
		if err := unix.Fstat(fd, &info); err != nil {
			return err
		}
		if info.Mode&unix.S_IFMT != unix.S_IFREG || info.Uid != 0 || info.Mode&0077 != 0 || info.Size < stored {
			return ErrImportChanged
		}
		// Bytes beyond the checkpoint can survive an interrupted disk write.
		if info.Size != stored {
			if err := file.Truncate(stored); err != nil {
				return err
			}
		}
		if _, err := file.WriteAt(chunk, stored); err != nil {
			return err
		}
		if err := file.Sync(); err != nil {
			return err
		}
		committed = stored + int64(len(chunk))
		return savePrivateJobRecord(dir, "offset.json", committed, true)
	})
	return committed, err
}

func openReceivedVMImport(ctx context.Context, path string, artifact VMExportArtifact) (_ *os.File, _ unix.Stat_t, err error) {
	dir := filepath.Dir(path)
	if !trustedImportDir(vmImportArchives) || !trustedImportDir(dir) {
		return nil, unix.Stat_t{}, ErrImportSource
	}
	file, info, err := openManagedVMExport(path)
	if err != nil {
		return nil, unix.Stat_t{}, err
	}
	defer func() {
		if err != nil {
			file.Close()
		}
	}()
	if info.Size != artifact.Bytes {
		return nil, unix.Stat_t{}, ErrImportChanged
	}
	hash := sha256.New()
	n, err := io.Copy(hash, &importContextReader{ctx: ctx, reader: io.NewSectionReader(file, 0, info.Size)})
	if err != nil {
		return nil, unix.Stat_t{}, err
	}
	if n != artifact.Bytes || fmt.Sprintf("%x", hash.Sum(nil)) != artifact.SHA256 {
		return nil, unix.Stat_t{}, ErrImportChecksum
	}
	return file, info, nil
}

func removeReceivedVMImport(ctx context.Context, id string) error {
	dir := filepath.Join(vmImportArchives, id)
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if !trustedImportDir(vmImportArchives) || !trustedImportDir(dir) {
		return ErrImportSource
	}
	return WithDefinitionLock(ctx, dir, true, func() error {
		for _, name := range []string{"archive.ova", "offset.json"} {
			if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if err := os.Remove(dir); err != nil {
			return err
		}
		return SyncDefinitions(vmImportArchives)
	})
}
