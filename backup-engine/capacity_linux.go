package backup

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

const repositoryCapacityName = "bbhyper-capacity.json"

type repositoryCapacity struct {
	MaximumBytes uint64 `json:"maximumBytes"`
}

func (r *Repository) configureCapacity(ctx context.Context, maximum uint64) error {
	if maximum == 0 || maximum > maximumRepositoryCapacity {
		return ErrRepositoryCapacity
	}
	lock, err := r.lock(unix.LOCK_EX)
	if err != nil {
		return err
	}
	defer lock.Close()
	current, err := r.capacityLimit()
	if err != nil {
		return err
	}
	if current == maximum {
		return nil
	}
	if current != 0 {
		return ErrManagedRepository
	}
	used, err := storedBackupBytes(ctx, r.root)
	if err != nil {
		return err
	}
	if used > maximum {
		return ErrRepositoryCapacity
	}
	record, err := json.Marshal(repositoryCapacity{MaximumBytes: maximum})
	if err != nil {
		return err
	}
	return publishMatchingMetadata(r, repositoryCapacityName, record)
}

func (r *Repository) capacityLimit() (uint64, error) {
	raw, err := readMetadata(r.root, repositoryCapacityName, 1024)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var capacity repositoryCapacity
	if json.Unmarshal(raw, &capacity) != nil || capacity.MaximumBytes == 0 || capacity.MaximumBytes > maximumRepositoryCapacity {
		return 0, ErrRepository
	}
	return capacity.MaximumBytes, nil
}

func storedBackupBytes(ctx context.Context, root *os.Root) (uint64, error) {
	var used uint64
	err := fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if path == "." {
			return nil
		}
		if name, _, nested := strings.Cut(path, "/"); !nested {
			point := strings.TrimPrefix(strings.TrimPrefix(name, retiredPointPrefix), ".partial-")
			if name != chunkDirectory && name != platformMetadataShelf && !ValidID(point) {
				if entry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() < 0 || uint64(info.Size()) > ^uint64(0)-used {
			return ErrRepository
		}
		used += uint64(info.Size())
		return nil
	})
	return used, err
}

func (s *Stage) reserveCapacity(size uint64) error {
	if s.capacityBytes == 0 {
		return nil
	}
	if s.reservedBytes > s.capacityBytes || size > s.capacityBytes-s.reservedBytes {
		return ErrRepositoryCapacity
	}
	s.reservedBytes += size
	return nil
}
