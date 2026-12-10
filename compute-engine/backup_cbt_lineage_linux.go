package compute

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// Only privileged host jobs may carry a checkpoint identity to a new inode.
// The attribute is bound to the VM, disk and its current filesystem inode so
// an image copy that preserves attributes cannot inherit this permission.
const backupCheckpointAttribute = "trusted.bbhyper.cbt-lineage"

func backupCheckpointPrefix(file *os.File, vmID, diskID string) (string, error) {
	stamp, err := stampMoveDisk(file)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("v1/%s/%s/%d:%d:%d/", vmID, diskID, stamp.Filesystem[0], stamp.Filesystem[1], stamp.Inode), nil
}

func backupCheckpointIdentity(disk openDiskImport, vmID, diskID string) string {
	var attribute [256]byte
	size, err := unix.Fgetxattr(int(disk.file.Fd()), backupCheckpointAttribute, attribute[:])
	if errors.Is(err, unix.ENODATA) || errors.Is(err, unix.EOPNOTSUPP) {
		return backupDiskIdentity(disk)
	}
	if err != nil {
		return ""
	}
	prefix, err := backupCheckpointPrefix(disk.file, vmID, diskID)
	origin, found := strings.CutPrefix(string(attribute[:size]), prefix)
	if err != nil || !found || !ValidMediaDigest(origin) {
		// Inodes can be reused after a move. An invalid existing attribute
		// cannot fall back to the legacy inode-only identity.
		return ""
	}
	return origin
}

func armBackupCheckpointIdentity(disk openDiskImport, vmID, diskID, current string) (string, error) {
	if current != "" && current != backupDiskIdentity(disk) {
		return current, nil
	}
	// Newly recorded points use a fresh identity so lost attributes or reused
	// inodes cannot reconnect them to an unrelated image.
	origin := fmt.Sprintf("%x", sha256.Sum256([]byte("bbhyper-cbt-origin/v1/"+NewID())))
	if err := setBackupCheckpointIdentity(disk.file, vmID, diskID, origin); err != nil {
		return current, err
	}
	return origin, nil
}

func clearBackupCheckpointIdentity(target *os.File) error {
	fd := int(target.Fd())
	_, err := unix.Fgetxattr(fd, backupCheckpointAttribute, nil)
	if errors.Is(err, unix.ENODATA) || errors.Is(err, unix.EOPNOTSUPP) {
		return nil
	}
	if err != nil {
		return err
	}
	return unix.Fremovexattr(fd, backupCheckpointAttribute)
}

func setBackupCheckpointIdentity(target *os.File, vmID, diskID, origin string) error {
	prefix, err := backupCheckpointPrefix(target, vmID, diskID)
	if err != nil {
		return err
	}
	return unix.Fsetxattr(int(target.Fd()), backupCheckpointAttribute, []byte(prefix+origin), 0)
}
