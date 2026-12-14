package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func localDatastoreFormatTools() bool {
	for _, binary := range []string{"lsblk", "wipefs", "blkid", "mkfs.ext4"} {
		if _, err := exec.LookPath(binary); err != nil {
			return false
		}
	}
	return true
}

func ReadLocalDatastoreCandidates(ctx context.Context) (ZFSPoolCandidates, error) {
	if !localDatastoreFormatTools() {
		return ZFSPoolCandidates{}, ErrLocalDatastoreUnsupported
	}
	return readStorageCandidateDisks(ctx, nil, true)
}

// PrepareLocalDatastoreFilesystem formats only a verified blank disk.
// Keep the device pinned and flocked through verification and formatting.
// A matching ext4 UUID can be recognized by a resumed job.
func PrepareLocalDatastoreFilesystem(ctx context.Context, jobID string, plan LocalDatastorePlan) (LocalDatastoreFilesystem, error) {
	if !plan.Valid() || !localDatastoreUUID.MatchString(jobID) || !localDatastoreFormatTools() {
		return LocalDatastoreFilesystem{}, ErrLocalDatastoreUnsupported
	}
	inventory, err := readStorageCandidateDisks(ctx, map[string]bool{plan.Disk.ID: true}, true)
	if err != nil {
		return LocalDatastoreFilesystem{}, errors.Join(ErrLocalDatastoreUnconfirmed, err)
	}
	if len(inventory.Disks) != 1 {
		return LocalDatastoreFilesystem{}, ErrLocalDatastoreDiskChanged
	}
	disk := inventory.Disks[0]
	if disk.Blocked != "" && disk.Blocked != "signature" {
		return LocalDatastoreFilesystem{}, ErrLocalDatastoreDiskChanged
	}
	if disk.Blocked == "" && disk.ZFSPoolDiskRef != plan.Disk {
		return LocalDatastoreFilesystem{}, ErrLocalDatastoreDiskChanged
	}
	device, err := openLocalDatastoreDevice(disk)
	if err != nil {
		return LocalDatastoreFilesystem{}, err
	}
	defer device.Close()
	// Use a separate exclusive claim for the final signature check. Passing
	// that claim to mkfs would make its own exclusive open fail with EBUSY.
	claim, err := os.OpenFile(fmt.Sprintf("/proc/self/fd/%d", device.Fd()), os.O_RDWR|os.O_EXCL, 0)
	if err != nil {
		return LocalDatastoreFilesystem{}, errors.Join(ErrLocalDatastoreDiskChanged, err)
	}
	signatures, err := probeBlockSignatures(ctx, "wipefs", device)
	err = errors.Join(err, claim.Close())
	if err != nil {
		return LocalDatastoreFilesystem{}, errors.Join(ErrLocalDatastoreUnconfirmed, err)
	}
	source := LocalDatastoreFilesystem{UUID: jobID, ByID: disk.ByID}
	if len(signatures) != 0 {
		if len(signatures) == 1 && signatures[0] == "ext4" && probeLocalFilesystem(ctx, device, source) {
			return source, notifyLocalDatastoreDevice(ctx, disk, device)
		}
		return LocalDatastoreFilesystem{}, ErrLocalDatastoreDiskChanged
	}
	if disk.Blocked != "" || !sameLocalDatastoreDevice(disk, device) || ctx.Err() != nil {
		return LocalDatastoreFilesystem{}, ErrLocalDatastoreDiskChanged
	}

	format := exec.CommandContext(ctx, "mkfs.ext4", "-F", "-q", "-U", jobID, "-E", "nodiscard", "/proc/self/fd/3")
	format.ExtraFiles = []*os.File{device}
	format.WaitDelay = time.Second
	if output, err := format.CombinedOutput(); err != nil {
		slog.Error("local datastore mkfs.ext4 failed", "job", jobID, "device", disk.Device,
			"error", err, "diagnostic", strings.TrimSpace(string(output)))
		return LocalDatastoreFilesystem{}, errors.Join(ErrLocalDatastoreUnconfirmed, err)
	}
	if err := device.Sync(); err != nil || !sameLocalDatastoreDevice(disk, device) ||
		!probeLocalFilesystem(ctx, device, source) {
		return LocalDatastoreFilesystem{}, errors.Join(ErrLocalDatastoreUnconfirmed, err)
	}
	return source, notifyLocalDatastoreDevice(ctx, disk, device)
}

func notifyLocalDatastoreDevice(ctx context.Context, disk ZFSPoolDisk, device *os.File) error {
	if disk.ByID != "" {
		return nil
	}
	if err := device.Close(); err != nil {
		return errors.Join(ErrLocalDatastoreUnconfirmed, err)
	}
	command := exec.CommandContext(ctx, "/usr/bin/systemd-run", "--quiet", "--wait", "--collect",
		"--property=RuntimeMaxSec=10s", "--", "/usr/bin/udevadm", "trigger", "--action=change",
		"--subsystem-match=block", "--sysname-match="+filepath.Base(disk.Device))
	if err := command.Run(); err != nil {
		return errors.Join(ErrLocalDatastoreUnconfirmed, err)
	}
	return nil
}

func openLocalDatastoreDevice(disk ZFSPoolDisk) (*os.File, error) {
	fd, err := unix.Open(disk.Device, unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, errors.Join(ErrLocalDatastoreDiskChanged, err)
	}
	device := os.NewFile(uintptr(fd), disk.Device)
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		device.Close()
		return nil, errors.Join(ErrLocalDatastoreDiskChanged, err)
	}
	if !sameLocalDatastoreDevice(disk, device) {
		device.Close()
		return nil, ErrLocalDatastoreDiskChanged
	}
	return device, nil
}

func sameLocalDatastoreDevice(disk ZFSPoolDisk, device *os.File) bool {
	var stat unix.Stat_t
	if err := unix.Fstat(int(device.Fd()), &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFBLK ||
		fmt.Sprintf("%d:%d", unix.Major(stat.Rdev), unix.Minor(stat.Rdev)) != disk.majorMinor {
		return false
	}
	sequence, ok := zfsDiskSequence(filepath.Join("/sys/class/block", filepath.Base(disk.Device)))
	return storageCandidateLinkMatches(disk) && ok && sequence == disk.sequence
}

func probeLocalFilesystem(ctx context.Context, device *os.File, source LocalDatastoreFilesystem) bool {
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probe, "blkid", "-p", "-s", "TYPE", "-s", "UUID", "-o", "export", "/proc/self/fd/3")
	cmd.ExtraFiles = []*os.File{device}
	cmd.WaitDelay = time.Second
	output, err := cmd.Output()
	if err != nil {
		return false
	}
	fields := strings.Split(strings.TrimSpace(string(output)), "\n")
	var kind, id string
	for _, field := range fields {
		key, value, _ := strings.Cut(field, "=")
		switch key {
		case "TYPE":
			kind = value
		case "UUID":
			id = value
		}
	}
	return kind == source.filesystemType() && id == source.UUID
}
