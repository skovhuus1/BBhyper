package backup

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func backupDirectoryMountID(directory *os.File) string {
	var stat unix.Statx_t
	if unix.Statx(int(directory.Fd()), "", unix.AT_EMPTY_PATH|unix.AT_STATX_DONT_SYNC, unix.STATX_MNT_ID, &stat) != nil ||
		stat.Mask&unix.STATX_MNT_ID == 0 || stat.Mnt_id == 0 {
		return ""
	}
	return strconv.FormatUint(stat.Mnt_id, 10)
}

func mountedUSBFilesystem(root, filesystem, source string) bool {
	if root != "/" || (filesystem != "ext4" && filesystem != "xfs") || !strings.HasPrefix(source, "/dev/") {
		return false
	}
	var device unix.Stat_t
	if unix.Stat(source, &device) != nil || device.Mode&unix.S_IFMT != unix.S_IFBLK {
		return false
	}
	sysfs := fmt.Sprintf("/sys/dev/block/%d:%d", unix.Major(device.Rdev), unix.Minor(device.Rdev))
	return usbBlockDevice(sysfs, 0)
}

func usbBlockDevice(block string, depth int) bool {
	if depth >= 8 {
		return false
	}
	device, err := filepath.EvalSymlinks(block)
	if err != nil {
		return false
	}
	// A mapped device is removable when all its backing devices are USB.
	if slaves, err := os.ReadDir(filepath.Join(device, "slaves")); err == nil && len(slaves) != 0 {
		for _, slave := range slaves {
			if !usbBlockDevice(filepath.Join(device, "slaves", slave.Name()), depth+1) {
				return false
			}
		}
		return true
	}
	for path := device; path != string(filepath.Separator); path = filepath.Dir(path) {
		if subsystem, err := filepath.Readlink(filepath.Join(path, "subsystem")); err == nil && filepath.Base(subsystem) == "usb" {
			return true
		}
	}
	return false
}

func externalBackupMountRoot(path string) (string, bool) {
	mountedPath, ok := strings.CutPrefix(path, localBackupVolumes+"/")
	volume, _, subdirectory := strings.Cut(mountedPath, "/")
	if !ok || !subdirectory || volume == "" {
		return "", false
	}
	return filepath.Join(localBackupVolumes, volume), true
}

func verifiedExternalBackupMount(root string, directory *os.File) bool {
	id := backupDirectoryMountID(directory)
	if id == "" {
		return false
	}
	table, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return false
	}
	defer table.Close()
	reader := bufio.NewScanner(table)
	reader.Buffer(make([]byte, 4096), 128<<10)
	for reader.Scan() {
		before, after, found := strings.Cut(reader.Text(), " - ")
		mount := strings.Fields(before)
		filesystem := strings.Fields(after)
		if found && len(mount) >= 6 && len(filesystem) >= 2 && mount[0] == id {
			return mountInfoEscapes.Replace(mount[4]) == root &&
				mountedUSBFilesystem(mount[3], filesystem[0], mountInfoEscapes.Replace(filesystem[1]))
		}
	}
	return false
}
