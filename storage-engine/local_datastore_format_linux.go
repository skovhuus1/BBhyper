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
	for _, binary := range []string{"lsblk", "wipefs", "blkid", "mkfs.ext4", "e2fsck"} {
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

func xfsFormatReady() bool {
	_, mk := exec.LookPath("mkfs.xfs")
	_, check := exec.LookPath("xfs_repair")
	return mk == nil && check == nil
}

// PrepareLocalDatastoreFilesystem requires either verified blank media or
// a separately confirmed, unmounted whole filesystem with the expected UUID.
// Keep the device pinned and flocked through verification and formatting.
// A matching ext4 UUID can be recognized by a resumed job.
func PrepareLocalDatastoreFilesystem(ctx context.Context, jobID string, plan LocalDatastorePlan) (LocalDatastoreFilesystem, error) {
	if !plan.Valid() || !localDatastoreUUID.MatchString(jobID) || !localDatastoreFormatTools() {
		return LocalDatastoreFilesystem{}, ErrLocalDatastoreUnsupported
	}
	if jobID == plan.ReplaceID || plan.Format == "xfs" && !xfsFormatReady() {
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
	source := LocalDatastoreFilesystem{UUID: jobID, ByID: disk.ByID, Type: plan.Format}
	if len(signatures) != 0 {
		if len(signatures) == 1 && signatures[0] == source.filesystemType() && probeLocalFilesystem(ctx, device, source) {
			// A UUID can appear before mkfs has finished writing group metadata.
			// Never mount or repair an incomplete filesystem on a retry.
			verify := exec.CommandContext(ctx, "e2fsck", "-fn", "/proc/self/fd/3")
			if source.Type == "xfs" {
				verify = exec.CommandContext(ctx, "xfs_repair", "-n", "/proc/self/fd/3")
			}
			verify.ExtraFiles = []*os.File{device}
			verify.WaitDelay = time.Second
			if err := verify.Run(); err != nil {
				return LocalDatastoreFilesystem{}, errors.Join(ErrLocalDatastoreFormatReview, err)
			}
			return source, notifyLocalDatastoreDevice(ctx, disk, device, source)
		}
		old := LocalDatastoreFilesystem{UUID: plan.ReplaceID, Type: plan.ReplaceType, ByID: disk.ByID}
		if disk.Blocked != "signature" || disk.ZFSPoolDiskRef != plan.Disk || plan.ReplaceID == "" || len(signatures) != 1 || signatures[0] != plan.ReplaceType || !probeLocalFilesystem(ctx, device, old) {
			return LocalDatastoreFilesystem{}, ErrLocalDatastoreDiskChanged
		}
		registered, err := localDatastoreDefinitions()
		if err != nil {
			return LocalDatastoreFilesystem{}, err
		}
		for _, store := range registered {
			if store.Source.UUID == old.UUID || old.ByID != "" && store.Source.ByID == old.ByID {
				return LocalDatastoreFilesystem{}, ErrLocalDatastoreInUse
			}
		}
		imports, err := readLocalImportDisks(ctx)
		if err != nil {
			return LocalDatastoreFilesystem{}, err
		}
		found := false
		for _, item := range imports {
			c := item.candidate
			if c.Device == disk.Device && c.Parent == "" && c.LocalDatastoreFilesystem == old && item.numbers == disk.majorMinor {
				found = true
			}
		}
		if !found {
			return LocalDatastoreFilesystem{}, ErrLocalDatastoreDiskChanged
		}
	} else if disk.Blocked != "" || plan.ReplaceID != "" {
		return LocalDatastoreFilesystem{}, ErrLocalDatastoreDiskChanged
	}
	if !sameLocalDatastoreDevice(disk, device) || ctx.Err() != nil {
		return LocalDatastoreFilesystem{}, ErrLocalDatastoreDiskChanged
	}

	// Do not kill mkfs in the middle of a superblock write if the manager
	// disconnects. The agent still holds the device and directory locks.
	formatCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return LocalDatastoreFilesystem{}, errors.Join(ErrLocalDatastoreUnconfirmed, err)
	}
	format := exec.CommandContext(formatCtx, "mkfs.ext4", "-F", "-q", "-U", jobID, "-E", "nodiscard", "/proc/self/fd/3")
	if plan.Format == "xfs" {
		format = exec.CommandContext(formatCtx, "mkfs.xfs", "-f", "-K", "-q", "-m", "uuid="+jobID, "/proc/self/fd/3")
	}
	format.ExtraFiles = []*os.File{device}
	format.WaitDelay = time.Second
	if err := claimLocalFormat(localDatastoreConfig, jobID); err != nil {
		return LocalDatastoreFilesystem{}, err
	}
	if output, err := format.CombinedOutput(); err != nil {
		slog.Error("local datastore format failed", "filesystem", source.filesystemType(), "job", jobID, "device", disk.Device,
			"error", err, "diagnostic", strings.TrimSpace(string(output)))
		return LocalDatastoreFilesystem{}, errors.Join(ErrLocalDatastoreUnconfirmed, err)
	}
	if err := device.Sync(); err != nil || !sameLocalDatastoreDevice(disk, device) ||
		!probeLocalFilesystem(ctx, device, source) {
		return LocalDatastoreFilesystem{}, errors.Join(ErrLocalDatastoreUnconfirmed, err)
	}
	return source, notifyLocalDatastoreDevice(ctx, disk, device, source)
}

// Keep the marker across agent restarts. A previously interrupted format
// may have left no readable signatures. Replaying a request is never
// permission to invoke mkfs twice, even if the device appears blank.
func claimLocalFormat(dir, jobID string) error {
	f, err := os.OpenFile(filepath.Join(dir, ".format-"+jobID), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		return ErrLocalDatastoreFormatReview
	}
	if err != nil {
		return errors.Join(ErrLocalDatastoreUnconfirmed, err)
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return errors.Join(ErrLocalDatastoreUnconfirmed, err)
	}
	parent, err := os.Open(dir)
	if err != nil {
		return errors.Join(ErrLocalDatastoreUnconfirmed, err)
	}
	if err := errors.Join(parent.Sync(), parent.Close()); err != nil {
		return errors.Join(ErrLocalDatastoreUnconfirmed, err)
	}
	return nil
}

func notifyLocalDatastoreDevice(ctx context.Context, disk ZFSPoolDisk, device *os.File, source LocalDatastoreFilesystem) error {
	if !sameLocalDatastoreDevice(disk, device) {
		return ErrLocalDatastoreDiskChanged
	}
	if disk.ByID != "" && source.Type == "" {
		return nil
	}
	if err := device.Close(); err != nil {
		return errors.Join(ErrLocalDatastoreUnconfirmed, err)
	}
	// udev needs the exclusive flock released. Verify both disk sequence and
	// device number again after releasing it, including on a replay.
	check := func() (bool, error) {
		seq, ok := zfsDiskSequence(filepath.Join("/sys/class/block", filepath.Base(disk.Device)))
		if !ok || seq != disk.sequence {
			return false, ErrLocalDatastoreDiskChanged
		}
		var stat unix.Stat_t
		if err := unix.Stat("/dev/disk/by-uuid/"+source.UUID, &stat); err != nil {
			if errors.Is(err, unix.ENOENT) {
				return false, nil
			}
			return false, errors.Join(ErrLocalDatastoreUnconfirmed, err)
		}
		if stat.Mode&unix.S_IFMT != unix.S_IFBLK || fmt.Sprintf("%d:%d", unix.Major(stat.Rdev), unix.Minor(stat.Rdev)) != disk.majorMinor {
			return false, ErrLocalDatastoreDiskChanged
		}
		return true, nil
	}
	return awaitLocalDatastoreLink(ctx, check, func(ctx context.Context) error {
		command := exec.CommandContext(ctx, "/usr/bin/systemd-run", "--quiet", "--wait", "--collect",
			"--property=RuntimeMaxSec=10s", "--", "/usr/bin/udevadm", "trigger", "--action=change",
			"--subsystem-match=block", "--sysname-match="+filepath.Base(disk.Device))
		command.WaitDelay = time.Second
		if output, err := command.CombinedOutput(); err != nil {
			return fmt.Errorf("refresh block device: %w: %s", err, strings.TrimSpace(string(output)))
		}
		return nil
	})
}

func awaitLocalDatastoreLink(ctx context.Context, check func() (bool, error), trigger func(context.Context) error) error {
	if ready, err := check(); err != nil || ready {
		return err
	}
	wait, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := wait.Err(); err != nil {
		return errors.Join(ErrLocalDatastoreUnconfirmed, err)
	}
	triggerErr := trigger(wait)
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	for {
		if ready, err := check(); err != nil || ready {
			return err
		}
		select {
		case <-wait.Done():
			return errors.Join(ErrLocalDatastoreUnconfirmed, ErrLocalDatastoreLink, fmt.Errorf("wait for verified filesystem UUID: %w", wait.Err()), triggerErr)
		case <-tick.C:
		}
	}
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
