package container

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func rootOwned(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == 0
}

func syncFilesystem(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return unix.Syncfs(int(dir.Fd()))
}

func allowGuestTraversal(path string, uid int) error {
	// Linux POSIX ACL xattr format. The named UID can traverse the directory,
	// while filesystem metadata remains owned by root and unavailable to it.
	const undefinedID = ^uint32(0)
	entries := []struct {
		tag, permission uint16
		id              uint32
	}{
		{0x01, 7, undefinedID}, // Owner
		{0x02, 1, uint32(uid)},
		{0x04, 0, undefinedID}, // Owning group
		{0x10, 1, undefinedID}, // Effective mask
		{0x20, 0, undefinedID}, // Other
	}
	data := binary.LittleEndian.AppendUint32(nil, 2)
	for _, entry := range entries {
		data = binary.LittleEndian.AppendUint16(data, entry.tag)
		data = binary.LittleEndian.AppendUint16(data, entry.permission)
		data = binary.LittleEndian.AppendUint32(data, entry.id)
	}
	return unix.Setxattr(path, "system.posix_acl_access", data, 0)
}

func taskCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"PATH=/usr/bin:/usr/sbin:/bin:/sbin", "LANG=C", "LC_ALL=C"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

func withOfflineLock(path string, perform func() error) error {
	fd, err := syscall.Open(path, syscall.O_CREAT|syscall.O_CLOEXEC|syscall.O_NOFOLLOW|syscall.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); errors.Is(err, syscall.EWOULDBLOCK) {
		return ErrState
	} else if err != nil {
		return err
	}
	return perform()
}
