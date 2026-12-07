//go:build linux

package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const fsGetUUID = uintptr(0x80111500) // FS_IOC_GETFSUUID for struct fsuuid2 on Linux amd64 and arm64.

var ErrLocalDiskIdentityUnavailable = errors.New("the filesystem cannot prove the identity of this original VM disk")

// LocalDiskIdentity identifies the original file across mounts and boots. Disk
// contents, allocation, device number and modification time may change during use.
func LocalDiskIdentity(ctx context.Context, file *os.File) (string, error) {
	var info unix.Statx_t
	required := unix.STATX_TYPE | unix.STATX_INO | unix.STATX_BTIME | unix.STATX_NLINK
	mask := required | unix.STATX_SUBVOL
	if err := unix.Statx(int(file.Fd()), "", unix.AT_EMPTY_PATH, mask, &info); err != nil {
		return "", errors.Join(ErrLocalDiskIdentityUnavailable, err)
	}
	if info.Mask&uint32(required) != uint32(required) || info.Mode&unix.S_IFMT != unix.S_IFREG ||
		info.Ino == 0 || info.Nlink != 1 || info.Btime.Sec <= 0 {
		return "", ErrLocalDiskIdentityUnavailable
	}
	uuid, err := localFilesystemUUID(ctx, file, info.Dev_major, info.Dev_minor)
	if err != nil {
		return "", err
	}
	token := fmt.Sprintf("bbhyper-local-disk-v1/%s/%d/%d/%d", uuid, info.Ino, info.Btime.Sec, info.Btime.Nsec)
	var filesystem unix.Statfs_t
	if err := unix.Fstatfs(int(file.Fd()), &filesystem); err != nil {
		return "", errors.Join(ErrLocalDiskIdentityUnavailable, err)
	}
	if filesystem.Type == unix.BTRFS_SUPER_MAGIC {
		// Subvolume snapshots can repeat the inode number and birth time.
		if info.Mask&unix.STATX_SUBVOL == 0 || info.Subvol == 0 {
			return "", ErrLocalDiskIdentityUnavailable
		}
		token += fmt.Sprintf("/subvolume/%d", info.Subvol)
	}
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:]), nil
}

func localFilesystemUUID(ctx context.Context, file *os.File, major, minor uint32) (string, error) {
	if runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64" {
		var uuid [17]byte
		_, _, errno := unix.Syscall(unix.SYS_IOCTL, file.Fd(), fsGetUUID, uintptr(unsafe.Pointer(&uuid[0])))
		if errno == 0 && uuid[0] == 16 && !bytes.Equal(uuid[1:], make([]byte, 16)) {
			return hex.EncodeToString(uuid[1:]), nil
		}
	}
	// Some installed filesystem drivers expose the UUID through blkid only.
	// Verify the block descriptor matches the pinned file's device before probing.
	if major == 0 {
		return "", ErrLocalDiskIdentityUnavailable
	}
	name := fmt.Sprintf("/dev/block/%d:%d", major, minor)
	device, err := os.OpenFile(name, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", errors.Join(ErrLocalDiskIdentityUnavailable, err)
	}
	defer device.Close()
	var info unix.Stat_t
	if err := unix.Fstat(int(device.Fd()), &info); err != nil || info.Mode&unix.S_IFMT != unix.S_IFBLK ||
		info.Rdev != unix.Mkdev(major, minor) {
		return "", errors.Join(ErrLocalDiskIdentityUnavailable, err)
	}
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	command := exec.CommandContext(probe, "/usr/sbin/blkid", "-p", "-s", "UUID", "-o", "value", "/proc/self/fd/3")
	command.ExtraFiles = []*os.File{device}
	result, err := command.Output()
	uuid := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(string(result))), "-", "")
	raw, parseErr := hex.DecodeString(uuid)
	if err != nil || parseErr != nil || len(raw) != 16 || bytes.Equal(raw, make([]byte, 16)) {
		return "", errors.Join(ErrLocalDiskIdentityUnavailable, err, parseErr)
	}
	return uuid, nil
}
