package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

type localImportDisk struct {
	candidate LocalDatastoreImport
	numbers   string
}

func readLocalImportDisks(ctx context.Context) ([]localImportDisk, error) {
	list, err := exec.LookPath("lsblk")
	if err != nil {
		return nil, ErrLocalDatastoreUnsupported
	}
	data, err := runZFSQuery(ctx, 5*time.Second, list, "--json", "--bytes", "--tree=KNAME",
		"--output", "KNAME,PATH,MAJ:MIN,TYPE,TRAN,SIZE,RO,FSTYPE,UUID,MOUNTPOINTS")
	var inventory struct {
		Devices []zfsBlockDevice `json:"blockdevices"`
	}
	if err != nil || json.Unmarshal(data, &inventory) != nil || inventory.Devices == nil {
		return nil, errors.Join(ErrLocalDatastoreUnconfirmed, err)
	}
	links, err := diskIDLinks()
	if err != nil {
		return nil, errors.Join(ErrLocalDatastoreUnconfirmed, err)
	}
	boot := readBlockValue("/proc/sys/kernel/random/boot_id")
	if !localDatastoreUUID.MatchString(boot) {
		return nil, ErrLocalDatastoreUnconfirmed
	}
	devicesByUUID := make(map[string]string)
	recordLocalFilesystemUUIDs(inventory.Devices, devicesByUUID)
	var result []localImportDisk
	for _, root := range inventory.Devices {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if root.Type != "disk" || root.ReadOnly == nil || *root.ReadOnly ||
			slices.Contains([]string{"iscsi", "fc", "fcoe", "srp"}, root.Transport) {
			continue
		}
		if localDiskSysfs(root.Path) == "" {
			continue
		}
		if disk, ok := localImportDevice(root, "", links, devicesByUUID, boot); ok {
			result = append(result, disk)
		}
		for _, child := range root.Children {
			if child.Type != "part" || localPhysicalParent(child.Path) != root.Path {
				continue
			}
			if disk, ok := localImportDevice(child, root.Path, links, devicesByUUID, boot); ok {
				result = append(result, disk)
			}
		}
	}
	slices.SortFunc(result, func(a, b localImportDisk) int {
		return strings.Compare(a.candidate.Device, b.candidate.Device)
	})
	return slices.CompactFunc(result, func(a, b localImportDisk) bool {
		return a.candidate.Device == b.candidate.Device
	}), nil
}

func recordLocalFilesystemUUIDs(blocks []zfsBlockDevice, devicesByUUID map[string]string) {
	for _, block := range blocks {
		if localDatastoreUUID.MatchString(block.UUID) {
			switch first, seen := devicesByUUID[block.UUID]; {
			case !seen:
				devicesByUUID[block.UUID] = block.Path
			case first != block.Path:
				devicesByUUID[block.UUID] = ""
			}
		}
		recordLocalFilesystemUUIDs(block.Children, devicesByUUID)
	}
}

func localImportDevice(block zfsBlockDevice, parent string, links, devicesByUUID map[string]string, boot string) (localImportDisk, bool) {
	if block.Path != "/dev/"+block.KName || block.ReadOnly == nil || *block.ReadOnly || block.Size == 0 ||
		!supportedLocalFilesystem(block.Filesystem) || devicesByUUID[block.UUID] != block.Path ||
		len(block.Children) != 0 || slices.ContainsFunc(block.Mountpoints, func(path string) bool { return path != "" }) {
		return localImportDisk{}, false
	}
	source := LocalDatastoreFilesystem{UUID: block.UUID, ByID: links[block.Path], Type: block.Filesystem}
	candidate := LocalDatastoreImport{LocalDatastoreFilesystem: source, Device: block.Path, Parent: parent, SizeBytes: block.Size}
	candidate.ID = zfsDiskHash("local-filesystem", source.UUID, source.mountDevice())
	disk := localImportDisk{candidate: candidate, numbers: block.MajorMinor}
	disk.candidate.Revision = disk.readRevision(boot)
	return disk, disk.candidate.Valid()
}

func localDiskSysfs(device string) string {
	if !zfsKernelDevice.MatchString(device) {
		return ""
	}
	sysfs, err := filepath.EvalSymlinks(filepath.Join("/sys/class/block", filepath.Base(device)))
	if err != nil || !strings.HasPrefix(sysfs, "/sys/devices/") || strings.HasPrefix(sysfs, "/sys/devices/virtual/") {
		return ""
	}
	return sysfs
}

func localPhysicalParent(device string) string {
	sysfs := localDiskSysfs(device)
	if sysfs == "" || readBlockValue(filepath.Join(sysfs, "partition")) == "" {
		return ""
	}
	parent := "/dev/" + filepath.Base(filepath.Dir(sysfs))
	if localDiskSysfs(parent) != filepath.Dir(sysfs) {
		return ""
	}
	return parent
}

func (disk localImportDisk) readRevision(boot string) string {
	candidate := disk.candidate
	sysfs := localDiskSysfs(candidate.Device)
	if sysfs == "" || localPhysicalParent(candidate.Device) != candidate.Parent ||
		readBlockValue(filepath.Join(sysfs, "dev")) != disk.numbers ||
		readBlockValue(filepath.Join(sysfs, "ro")) != "0" {
		return ""
	}
	sectors, err := strconv.ParseUint(readBlockValue(filepath.Join(sysfs, "size")), 10, 64)
	if err != nil || candidate.SizeBytes%512 != 0 || sectors != candidate.SizeBytes/512 {
		return ""
	}
	holders, err := os.ReadDir(filepath.Join(sysfs, "holders"))
	if err != nil || len(holders) != 0 {
		return ""
	}
	target, err := filepath.EvalSymlinks(candidate.mountDevice())
	if err != nil || target != candidate.Device {
		return ""
	}
	wholeDisk := sysfs
	var offset string
	if candidate.Parent != "" {
		wholeDisk = filepath.Dir(sysfs)
		offset = readBlockValue(filepath.Join(sysfs, "start"))
		if _, err := strconv.ParseUint(offset, 10, 64); err != nil {
			return ""
		}
	}
	sequence, ok := zfsDiskSequence(wholeDisk)
	if !ok {
		return ""
	}
	return zfsDiskHash(candidate.ID, boot, sysfs, disk.numbers, sequence, offset,
		strconv.FormatUint(sectors, 10), candidate.filesystemType())
}

func prepareLocalDatastoreImport(ctx context.Context, selected ZFSPoolDiskRef, uuid string) (LocalDatastoreFilesystem, error) {
	disks, err := readLocalImportDisks(ctx)
	if err != nil {
		return LocalDatastoreFilesystem{}, err
	}
	for _, disk := range disks {
		candidate := disk.candidate
		if candidate.UUID != uuid || candidate.ZFSPoolDiskRef != selected {
			continue
		}
		fd, err := unix.Open(candidate.Device, unix.O_EXCL|unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if err != nil {
			return LocalDatastoreFilesystem{}, errors.Join(ErrLocalDatastoreDiskChanged, err)
		}
		device := os.NewFile(uintptr(fd), candidate.Device)
		defer device.Close()
		var stat unix.Stat_t
		if unix.Fstat(fd, &stat) != nil || stat.Mode&unix.S_IFMT != unix.S_IFBLK ||
			fmt.Sprintf("%d:%d", unix.Major(stat.Rdev), unix.Minor(stat.Rdev)) != disk.numbers ||
			!probeLocalFilesystem(ctx, device, candidate.LocalDatastoreFilesystem) ||
			disk.readRevision(readBlockValue("/proc/sys/kernel/random/boot_id")) != selected.Revision {
			return LocalDatastoreFilesystem{}, ErrLocalDatastoreDiskChanged
		}
		return candidate.LocalDatastoreFilesystem, nil
	}
	return LocalDatastoreFilesystem{}, ErrLocalDatastoreDiskChanged
}
