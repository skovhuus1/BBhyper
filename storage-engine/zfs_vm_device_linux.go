//go:build linux && (amd64 || arm64)

package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// BLKZNAME is OpenZFS's _IOR(0x12, 125, char[256]) on Linux amd64 and arm64.
const zvolNameRequest = 0x8100127d

var zvolDevice = regexp.MustCompile(`^/dev/zd[0-9]+$`)

// OpenVMVolumeDevice pins the verified volume. The kernel identity is checked
// on the descriptor before relying on its path or returning it to a guest.
func OpenVMVolumeDevice(ctx context.Context, vmID string, ref VMVolumeRef, bytes uint64) (*os.File, error) {
	return openVMVolumeDevice(ctx, vmID, ref, bytes, true)
}

func OpenVMVolumeForRead(ctx context.Context, vmID string, ref VMVolumeRef, bytes uint64) (*os.File, error) {
	return openVMVolumeDevice(ctx, vmID, ref, bytes, false)
}

func openVMVolumeDevice(ctx context.Context, vmID string, ref VMVolumeRef, bytes uint64, writable bool) (*os.File, error) {
	return openVerifiedVMVolumeDevice(ctx, bytes, writable, func() (VMVolume, error) {
		return ReadVMVolume(ctx, vmID, ref)
	})
}

// OpenDevice pins the operation's staged zvol at the expected GUID. Ordinary
// VM storage lookup can only open the VM's canonical dataset.
func (disk IncomingVMVolume) OpenDevice(ctx context.Context, volumeGUID string) (*os.File, error) {
	if !ValidZFSGUID(volumeGUID) {
		return nil, ErrVMVolumeChanged
	}
	target, err := disk.target(ctx)
	if err != nil {
		return nil, err
	}
	return openVerifiedVMVolumeDevice(ctx, disk.SizeBytes, true, func() (VMVolume, error) {
		return disk.read(ctx, target, volumeGUID)
	})
}

func openVerifiedVMVolumeDevice(ctx context.Context, bytes uint64, writable bool, read func() (VMVolume, error)) (*os.File, error) {
	volume, err := read()
	if err != nil {
		return nil, err
	}
	if (writable && volume.ReadOnly) || volume.SizeBytes != bytes {
		return nil, ErrVMVolumeChanged
	}
	link := "/dev/zvol/" + strings.ReplaceAll(volume.Dataset, " ", "+")
	mode := unix.O_RDONLY
	if writable {
		mode = unix.O_RDWR
	}
	file, err := waitForVMVolumePath(ctx, func() (*os.File, error) {
		return openVMVolumePath(link, volume.Dataset, bytes, mode)
	})
	if errors.Is(err, ErrZFSUnavailable) && ctx.Err() == nil {
		// After a rename the dataset can exist while udev has no alias for
		// its block device. Only accept the kernel's matching dataset name.
		file, err = findVMVolumeBlockDevice(ctx, volume.Dataset, bytes, mode)
	}
	if err != nil {
		return nil, err
	}
	current, err := read()
	if err != nil || current.Ref != volume.Ref || current.Dataset != volume.Dataset || current.SizeBytes != bytes || (writable && current.ReadOnly) {
		file.Close()
		return nil, ErrVMVolumeChanged
	}
	return file, nil
}

// An existing udev link can still point to the old zvol while rename events
// are being processed. Accept a descriptor only after its kernel identity is
// verified and recheck the dataset GUID before returning it to the caller.
func waitForVMVolumePath(ctx context.Context, open func() (*os.File, error)) (*os.File, error) {
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := probe.Err(); err != nil {
			return nil, errors.Join(ErrZFSUnavailable, err)
		}
		file, err := open()
		if err == nil {
			return file, nil
		}
		if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, ErrVMVolumeChanged) &&
			!errors.Is(err, unix.ENODEV) && !errors.Is(err, unix.ENXIO) {
			return nil, err
		}
		select {
		case <-probe.Done():
			if ctx.Err() != nil {
				return nil, errors.Join(ErrZFSUnavailable, ctx.Err())
			}
			return nil, errors.Join(ErrZFSUnavailable, err)
		case <-ticker.C:
		}
	}
}

func openVMVolumePath(link, name string, bytes uint64, mode int) (*os.File, error) {
	path, err := filepath.EvalSymlinks(link)
	if err != nil {
		return nil, err
	}
	return openVMVolumeBlockDevice(path, name, bytes, mode)
}

func findVMVolumeBlockDevice(ctx context.Context, name string, bytes uint64, mode int) (*os.File, error) {
	paths, err := filepath.Glob("/dev/zd*")
	if err != nil {
		return nil, err
	}
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !zvolDevice.MatchString(path) {
			continue
		}
		file, err := openVMVolumeBlockDevice(path, name, bytes, unix.O_RDONLY)
		if err != nil {
			continue
		}
		if mode == unix.O_RDONLY {
			return file, nil
		}
		writable, err := openVMVolumeBlockDevice(path, name, bytes, mode)
		file.Close()
		return writable, err
	}
	return nil, ErrZFSUnavailable
}

func openVMVolumeBlockDevice(path, name string, bytes uint64, mode int) (*os.File, error) {
	if !zvolDevice.MatchString(path) {
		return nil, ErrZFSUnavailable
	}
	fd, err := unix.Open(path, mode|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	if err := checkVMVolumeDevice(file, bytes, mode); err != nil {
		file.Close()
		return nil, err
	}
	var dataset [256]byte
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), zvolNameRequest, uintptr(unsafe.Pointer(&dataset[0])))
	if errno != 0 || unix.ByteSliceToString(dataset[:]) != name {
		file.Close()
		return nil, ErrVMVolumeChanged
	}
	if err := unix.SetNonblock(fd, false); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

// CheckVMVolumeDevice also validates descriptors received across the VM sandbox.
func CheckVMVolumeDevice(file *os.File, expectedBytes uint64) error {
	return checkVMVolumeDevice(file, expectedBytes, unix.O_RDWR)
}

func CheckVMVolumeReadHandle(file *os.File, expectedBytes uint64) error {
	return checkVMVolumeDevice(file, expectedBytes, unix.O_RDONLY)
}

func checkVMVolumeDevice(file *os.File, expectedBytes uint64, mode int) error {
	fd := int(file.Fd())
	var device unix.Stat_t
	if err := unix.Fstat(fd, &device); err != nil || device.Mode&unix.S_IFMT != unix.S_IFBLK {
		return ErrVMVolumeChanged
	}
	flags, err := unix.FcntlInt(file.Fd(), unix.F_GETFL, 0)
	if err != nil || flags&unix.O_ACCMODE != mode {
		return ErrVMVolumeChanged
	}
	var bytes uint64
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), unix.BLKGETSIZE64, uintptr(unsafe.Pointer(&bytes)))
	if errno != 0 || bytes != expectedBytes {
		return ErrVMVolumeChanged
	}
	return nil
}
