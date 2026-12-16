package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// ExportMountedArchive streams a self-contained encrypted point to a dedicated
// filesystem, without relying on hard links or random writes on the medium.
// The mount ID is deliberately short-lived: after remount the caller must
// approve the new destination before starting another copy.
func ExportMountedArchive(ctx context.Context, repo *Repository, mount, mountID, identity, pointID, digest string) (OffsiteImportReceipt, error) {
	var empty OffsiteImportReceipt
	if !validConfigPath(mount) || mount == "/" || mountID == "" || !ValidID(pointID) || !digestPattern.MatchString(digest) {
		return empty, ErrRepository
	}
	dir, err := os.OpenFile(mount, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return empty, err
	}
	defer dir.Close()
	check := func() error {
		parent, err := os.Open(filepath.Dir(mount))
		if err != nil {
			return err
		}
		defer parent.Close()
		current, err := os.OpenFile(mount, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
		if err != nil {
			return err
		}
		defer current.Close()
		if parentID := archiveMountID(parent); parentID == "" || parentID == mountID || archiveMountID(current) != mountID || archiveMountID(dir) != mountID {
			return fmt.Errorf("%w: expected a distinct approved mount", ErrRepository)
		}
		return ctx.Err()
	}
	if err := check(); err != nil {
		return empty, err
	}
	keyDir, err := os.Open(filepath.Dir(identity))
	if err != nil {
		return empty, err
	}
	defer keyDir.Close()
	for _, src := range []*os.File{keyDir, repo.dir} {
		if id := archiveMountID(src); id == "" || id == mountID {
			return empty, ErrRepository
		}
	}
	keys, err := readOffsiteKeys(identity)
	if err != nil {
		return empty, err
	}
	point, err := repo.OpenPoint(pointID)
	if err != nil {
		return empty, err
	}
	defer point.Close()
	if point.SHA256 != digest {
		return empty, ErrIntegrity
	}
	fd := int(dir.Fd())
	name := pointID + ".bbh.age"
	verify := func(entry string) error {
		raw, err := unix.Openat(fd, entry, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		file := os.NewFile(uintptr(raw), entry)
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || archiveMountID(file) != mountID {
			return ErrIntegrity
		}
		_, err = readOffsiteArchive(ctx, file, pointID, digest, nil, keys.identities...)
		return err
	}
	receipt := OffsiteImportReceipt{PointID: pointID, ManifestSHA256: digest}
	if err := verify(name); err == nil {
		if err := check(); err != nil {
			return empty, err
		}
		receipt.Reused = true
		return receipt, dir.Sync()
	} else if !errors.Is(err, os.ErrNotExist) {
		return empty, err
	}
	temp, err := os.CreateTemp(fmt.Sprintf("/proc/self/fd/%d", fd), "."+pointID+"-*.partial")
	if err != nil {
		return empty, err
	}
	tmp := filepath.Base(temp.Name())
	published := false
	defer func() {
		if !published {
			_ = unix.Unlinkat(fd, tmp, 0)
		}
	}()
	writeErr := writeOffsiteArchive(ctx, temp, point, keys.recipients()...)
	if writeErr == nil {
		writeErr = temp.Sync()
	}
	if err := errors.Join(writeErr, temp.Close()); err != nil {
		return empty, err
	}
	if err := verify(tmp); err != nil {
		return empty, err
	}
	if err := check(); err != nil {
		return empty, err
	}
	if err := unix.Renameat2(fd, tmp, fd, name, unix.RENAME_NOREPLACE); err != nil {
		return empty, err
	}
	published = true
	if err := dir.Sync(); err != nil {
		return empty, err
	}
	if err := check(); err != nil {
		return empty, err
	}
	return receipt, nil
}

func archiveMountID(file *os.File) string {
	var stat unix.Statx_t
	if unix.Statx(int(file.Fd()), "", unix.AT_EMPTY_PATH|unix.AT_STATX_DONT_SYNC, unix.STATX_MNT_ID_UNIQUE, &stat) != nil || stat.Mask&unix.STATX_MNT_ID_UNIQUE == 0 || stat.Mnt_id == 0 {
		return ""
	}
	raw, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	boot := strings.TrimSpace(string(raw))
	if err != nil || !ValidID(boot) {
		return ""
	}
	return fmt.Sprintf("%s-%d", boot, stat.Mnt_id)
}

func ArchiveMountID(mount string) (string, error) {
	if !validConfigPath(mount) || mount == "/" {
		return "", ErrRepository
	}
	dir, err := os.OpenFile(mount, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	parent, err := os.Open(filepath.Dir(mount))
	if err != nil {
		return "", err
	}
	defer parent.Close()
	id, parentID := archiveMountID(dir), archiveMountID(parent)
	if id == "" || parentID == "" || id == parentID {
		return "", fmt.Errorf("%w: requires a separate filesystem and STATX_MNT_ID_UNIQUE", ErrRepository)
	}
	return id, nil
}
