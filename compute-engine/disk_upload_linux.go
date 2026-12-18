package compute

import (
	"bytes"
	"context"
	"errors"
	"golang.org/x/sys/unix"
	"io"
	"os"
)

func WriteDiskUpload(ctx context.Context, key, format string, offset int64, data []byte, action string) error {
	if !VMImportReady() {
		return ErrImportUnavailable
	}
	return writeDiskChunk(ctx, DiskImportInbox, key, format, offset, data, action)
}

// The final name is published without replacement only after the last byte
// reaches disk. A retried chunk must match the bytes already committed.
func writeDiskChunk(ctx context.Context, dir, key, format string, offset int64, data []byte, action string) error {
	name := DiskUploadName(key, format)
	if name == "" || offset < 0 || offset > DiskUploadLimit || int64(len(data)) > DiskUploadLimit-offset || len(data) > DiskUploadChunk {
		return ErrImportFormat
	}
	if action == "append" && (len(data) == 0 || offset%DiskUploadChunk != 0) || action != "append" && (len(data) != 0 || action != "finish" && action != "cancel") {
		return ErrImportFormat
	}
	return WithDefinitionLock(ctx, dir, true, func() error {
		root, err := os.OpenRoot(dir)
		if err != nil {
			return err
		}
		defer root.Close()
		part := "." + name + ".partial"
		if action == "cancel" {
			err = root.Remove(part)
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if info, e := root.Lstat(name); e == nil {
			if action == "finish" && info.Mode().IsRegular() && info.Size() == offset && offset > 0 {
				return nil
			}
			return ErrImportConflict
		} else if !errors.Is(e, os.ErrNotExist) {
			return e
		}
		flags := os.O_RDWR | unix.O_NOFOLLOW | unix.O_NONBLOCK
		if offset == 0 && action == "append" {
			flags |= os.O_CREATE
		}
		file, err := root.OpenFile(part, flags, 0600)
		if err != nil {
			return err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Mode()&0077 != 0 {
			return ErrImportSource
		}
		if action == "finish" {
			if offset == 0 || info.Size() != offset {
				return ErrImportChanged
			}
			if err = file.Sync(); err != nil {
				return err
			}
			if err = root.Link(part, name); err != nil {
				return err
			}
			if err = root.Remove(part); err != nil {
				return err
			}
			return SyncDefinitions(dir)
		}
		if info.Size() != offset {
			if info.Size() != offset+int64(len(data)) {
				return ErrImportChanged
			}
			previous := make([]byte, len(data))
			if _, err = file.ReadAt(previous, offset); err != nil || !bytes.Equal(previous, data) {
				return ErrImportChanged
			}
			return nil
		}
		var stat unix.Statfs_t
		if unix.Fstatfs(int(file.Fd()), &stat) != nil || stat.Bavail*uint64(stat.Bsize) < uint64(len(data))+(1<<30) {
			return ErrImportUnavailable
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if n, e := file.WriteAt(data, offset); e != nil || n != len(data) {
			_ = file.Truncate(offset)
			return io.ErrShortWrite
		}
		return file.Sync()
	})
}
