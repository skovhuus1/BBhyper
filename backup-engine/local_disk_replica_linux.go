package backup

import (
	"context"
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

const localDiskReplicaDirectory = ".bbhyper-disk-replicas"

// OpenLocalDiskReplica opens a replica repository on a verified managed
// datastore mount and returns its filesystem device for source separation.
func OpenLocalDiskReplica(ctx context.Context, storeID, vmID, replicaID string, create bool) (_ *Repository, device uint64, err error) {
	if !ValidID(vmID) || !ValidID(replicaID) {
		return nil, 0, ErrRepository
	}
	path := localDiskReplicaDirectory + "/" + vmID + "/" + replicaID
	dir, err := openVMStore(ctx, storeID, path, create, !create)
	if err != nil {
		return nil, 0, err
	}
	root, err := os.OpenRoot(fmt.Sprintf("/proc/self/fd/%d", dir.Fd()))
	if err != nil {
		dir.Close()
		return nil, 0, err
	}
	repository := &Repository{root: root, dir: dir, replica: true}
	defer func() {
		if err != nil {
			repository.Close()
		}
	}()
	if create {
		if err := initializeRepository(repository); err != nil {
			return nil, 0, err
		}
	}
	if err := repository.checkFormat(); err != nil {
		return nil, 0, errors.Join(ErrRepository, err)
	}
	var info unix.Stat_t
	if err := unix.Fstat(int(dir.Fd()), &info); err != nil {
		return nil, 0, err
	}
	return repository, uint64(info.Dev), nil
}
