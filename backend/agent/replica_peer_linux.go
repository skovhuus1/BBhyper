package agent

import (
	"context"
	"io"
	"os"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
)

func replicaPeerReady() bool {
	info, err := os.Lstat(backup.NativeBackupStateDir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return false
	}
	var fs unix.Statfs_t
	return unix.Statfs(backup.NativeBackupStateDir, &fs) == nil && fs.Flags&unix.ST_RDONLY == 0
}

func newReplicaPeer() *replicaPeer {
	return &replicaPeer{
		open: func(ctx context.Context, store, vm, replica string, create bool) (replicaRepository, error) {
			repository, _, err := backup.OpenLocalDiskReplica(ctx, store, vm, replica, create)
			return repository, err
		},
		lease:  func() (io.Closer, error) { return backup.BeginNativeDataTransfer() },
		grants: make(map[string]*replicaGrant),
		sends:  make(chan struct{}, 2),
	}
}
