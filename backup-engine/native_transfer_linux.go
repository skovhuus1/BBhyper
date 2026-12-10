package backup

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
	"virtualization-platform/host-os"
)

const nativeTransferLock = ".transfer-lock"

func (r *Repository) lockNativeTransfers(operation int) (*os.File, error) {
	file, err := r.root.OpenFile(nativeTransferLock, os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	info, err := privateStat(file, unix.S_IFREG)
	if err != nil || info.Nlink != 1 {
		file.Close()
		return nil, errors.Join(err, ErrNativeBackupNode)
	}
	if err := tryBackupLock(file, operation); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func beginNativeTransfer(repository *Repository, rebootReservation string) (*os.File, error) {
	lock, err := repository.lockNativeTransfers(unix.LOCK_SH)
	if err != nil {
		return nil, err
	}
	// Take the shared lock first. An accepted transfer is visible when the
	// reboot service creates the reservation and checks the exclusive lock.
	if _, err := os.Lstat(rebootReservation); !errors.Is(err, os.ErrNotExist) {
		lock.Close()
		if err != nil {
			return nil, err
		}
		return nil, ErrBusy
	}
	return lock, nil
}

// BeginNativeDataTransfer shares the node reboot guard with the backup receiver.
func BeginNativeDataTransfer() (*os.File, error) {
	directory, err := openDirectory(NativeBackupStateDir)
	if err != nil {
		return nil, err
	}
	defer directory.Close()
	return beginNativeTransfer(directory, "/"+hostos.RebootReservation)
}

// CheckNativeBackupTransfers confirms that the receiver can restart after the
// reboot service has reserved startup. New transfers must honor that reservation.
func CheckNativeBackupTransfers() error {
	return checkNativeBackupTransfers(NativeBackupStateDir)
}

func checkNativeBackupTransfers(directory string) error {
	if _, err := os.Lstat(filepath.Join(directory, nativeTransferLock)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	repository, err := openDirectory(directory)
	if err != nil {
		return err
	}
	defer repository.Close()
	lock, err := repository.lockNativeTransfers(unix.LOCK_EX)
	if err != nil {
		return err
	}
	return lock.Close()
}
