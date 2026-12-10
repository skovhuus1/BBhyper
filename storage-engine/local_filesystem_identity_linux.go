package storage

import (
	"crypto/sha256"
	"fmt"

	"golang.org/x/sys/unix"
)

func LocalFilesystemFingerprint(stat unix.Statfs_t) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%d:%v", stat.Type, stat.Fsid))
	return fmt.Sprintf("%x", sum)
}

// LocalMountedStorageID is shared by the mounted datastore inventory and the VM
// and backup definitions that reference it. Preserve its encoding for existing VMs.
func LocalMountedStorageID(location, fingerprint string) string {
	id := sha256.Sum256(fmt.Appendf(nil, "%s\n%s", location, fingerprint))
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:16])
}
