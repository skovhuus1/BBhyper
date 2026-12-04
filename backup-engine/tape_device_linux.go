package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Linux's SCSI tape UAPI in include/uapi/linux/mtio.h.
const (
	tapeForwardFile       = 1
	tapeWriteFilemark     = 5
	tapeRewind            = 6
	tapeOffline           = 7
	tapeEndOfData         = 12
	tapeSetBlockMode      = 20
	tapeSetDriverBuffer   = 24
	tapeVariableBlock     = 0
	tapeClearFastEnd      = 0x40000020
	tapeOnlineBit         = 0x01000000
	tapeWriteProtectedBit = 0x04000000
	tapeOpenDoorBit       = 0x00040000
	tapeIoctlOperate      = 0x40086d01
	tapeIoctlStatus       = 0x80006d02 | uintptr(unsafe.Sizeof(linuxTapeStatus{}))<<16
)

var (
	ErrTapeDriveUnavailable = errors.New("the selected Linux tape drive is unavailable")
	ErrTapeWriteProtected   = errors.New("the loaded tape volume is write protected")
	ErrTapePosition         = errors.New("the expected tape file position could not be established")
	tapeDeviceName          = regexp.MustCompile(`^nst[0-9]{1,6}$`)
	unixTapeBlank           = unix.ENODATA
)

type sequentialTape interface {
	io.ReadWriteCloser
	position(context.Context, uint32) error
	appendPosition(context.Context) (uint32, error)
	filemark(context.Context) error
	eject(context.Context) error
}

type linuxTape struct {
	*os.File
}

type linuxTapeOperation struct {
	operation int16
	_         int16
	count     int32
}

type linuxTapeStatus struct {
	deviceType   int
	residual     int
	deviceStatus int
	flags        int
	errors       int
	file         int32
	block        int32
}

func ListTapeDrives(ctx context.Context) ([]TapeDrive, error) {
	drives, err := discoverTapeDrives()
	if err != nil {
		return nil, err
	}
	for i := range drives {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		drive := &drives[i]
		file, err := openLinuxTape(*drive, false)
		if err != nil {
			drive.Busy = errors.Is(err, ErrBusy) || errors.Is(err, unix.EBUSY)
			continue
		}
		state, err := file.status()
		if err == nil {
			drive.Loaded = state.flags&tapeOnlineBit != 0 && state.flags&tapeOpenDoorBit == 0
			drive.WriteProtected = drive.Loaded && state.flags&tapeWriteProtectedBit != 0
		}
		file.Close()
	}
	return drives, nil
}

func discoverTapeDrives() ([]TapeDrive, error) {
	result := make([]TapeDrive, 0)
	seen := map[uint64]bool{}
	// Prefer a device identity that survives moving the drive to a new controller.
	for _, directory := range []string{"/dev/tape/by-id", "/dev/tape/by-path"} {
		entries, err := os.ReadDir(directory)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			path := filepath.Join(directory, entry.Name())
			device, physical, err := tapeDevicePath(path)
			if err != nil || seen[device] {
				continue
			}
			seen[device] = true
			model, _ := os.ReadFile(filepath.Join("/sys/class/scsi_tape", filepath.Base(physical), "device/model"))
			id := sha256.Sum256([]byte(path))
			result = append(result, TapeDrive{ID: hex.EncodeToString(id[:]), Path: path, Model: strings.TrimSpace(string(model))})
		}
	}
	slices.SortFunc(result, func(left, right TapeDrive) int { return strings.Compare(left.Path, right.Path) })
	return result, nil
}

func tapeDevicePath(path string) (uint64, string, error) {
	device, err := filepath.EvalSymlinks(path)
	if err != nil || filepath.Dir(device) != "/dev" || !tapeDeviceName.MatchString(filepath.Base(device)) {
		return 0, "", ErrTapeDriveUnavailable
	}
	var stat unix.Stat_t
	if err := unix.Lstat(device, &stat); err != nil || !nonRewindingSCSITape(stat) {
		return 0, "", ErrTapeDriveUnavailable
	}
	return uint64(stat.Rdev), device, nil
}

func nonRewindingSCSITape(stat unix.Stat_t) bool {
	return stat.Mode&unix.S_IFMT == unix.S_IFCHR && unix.Major(uint64(stat.Rdev)) == 9 &&
		unix.Minor(uint64(stat.Rdev))&0xe0 == 0x80 && stat.Uid == 0
}

func openTapeDrive(ctx context.Context, id string, write bool) (sequentialTape, error) {
	if !digestPattern.MatchString(id) {
		return nil, ErrTapeDriveUnavailable
	}
	drives, err := discoverTapeDrives()
	if err != nil {
		return nil, err
	}
	for _, drive := range drives {
		if drive.ID != id {
			continue
		}
		file, err := openLinuxTape(drive, write)
		if err != nil {
			return nil, err
		}
		if err := file.prepare(ctx, write); err != nil {
			file.Close()
			return nil, err
		}
		return file, nil
	}
	return nil, ErrTapeDriveUnavailable
}

func openLinuxTape(drive TapeDrive, write bool) (*linuxTape, error) {
	deviceNumber, path, err := tapeDevicePath(drive.Path)
	if err != nil {
		return nil, err
	}
	access := unix.O_RDONLY
	if write {
		access = unix.O_RDWR
	}
	fd, err := unix.Open(path, access|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	var opened unix.Stat_t
	if err := unix.Fstat(fd, &opened); err != nil || !nonRewindingSCSITape(opened) || uint64(opened.Rdev) != deviceNumber {
		file.Close()
		return nil, ErrTapeDriveUnavailable
	}
	if err := tryBackupLock(file, unix.LOCK_EX); err != nil {
		file.Close()
		return nil, err
	}
	return &linuxTape{File: file}, nil
}

func (t *linuxTape) prepare(ctx context.Context, write bool) error {
	state, err := t.status()
	if err != nil {
		return err
	}
	if state.flags&tapeOnlineBit == 0 || state.flags&tapeOpenDoorBit != 0 {
		return ErrTapeVolumeNeeded
	}
	if write && state.flags&tapeWriteProtectedBit != 0 {
		return ErrTapeWriteProtected
	}
	if state.deviceStatus&0xffffff != tapeVariableBlock {
		if err := t.operate(ctx, tapeSetBlockMode, tapeVariableBlock); err != nil {
			return err
		}
	}
	// Appending requires a known file number. Disable the driver's optional
	// fast end-of-data mode, which can discard that information.
	return t.operate(ctx, tapeSetDriverBuffer, tapeClearFastEnd)
}

func (t *linuxTape) position(ctx context.Context, file uint32) error {
	if file > 32767 {
		return ErrTapePosition
	}
	if err := t.operate(ctx, tapeRewind, 1); err != nil || file == 0 {
		return err
	}
	if err := t.operate(ctx, tapeForwardFile, int32(file)); err != nil {
		return err
	}
	state, err := t.status()
	if err != nil || state.file != int32(file) || state.block != 0 {
		return errors.Join(ErrTapePosition, err)
	}
	return nil
}

func (t *linuxTape) appendPosition(ctx context.Context) (uint32, error) {
	if err := t.operate(ctx, tapeEndOfData, 1); err != nil {
		return 0, err
	}
	state, err := t.status()
	if err != nil || state.file < 0 || state.file > 32767 || state.block != 0 {
		return 0, errors.Join(ErrTapePosition, err)
	}
	return uint32(state.file), nil
}

func (t *linuxTape) filemark(ctx context.Context) error { return t.operate(ctx, tapeWriteFilemark, 1) }
func (t *linuxTape) eject(ctx context.Context) error    { return t.operate(ctx, tapeOffline, 1) }

func (t *linuxTape) operate(ctx context.Context, operation int16, count int32) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	request := linuxTapeOperation{operation: operation, count: count}
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, t.Fd(), tapeIoctlOperate, uintptr(unsafe.Pointer(&request)))
	if errno != 0 {
		return fmt.Errorf("tape operation %d: %w", operation, errno)
	}
	return ctx.Err()
}

func (t *linuxTape) status() (linuxTapeStatus, error) {
	var state linuxTapeStatus
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, t.Fd(), tapeIoctlStatus, uintptr(unsafe.Pointer(&state)))
	if errno != 0 {
		return state, errno
	}
	return state, nil
}
