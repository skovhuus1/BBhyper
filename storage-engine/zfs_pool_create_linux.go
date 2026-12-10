package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

type zfsBlockDevice struct {
	KName       string           `json:"kname"`
	Path        string           `json:"path"`
	MajorMinor  string           `json:"maj:min"`
	Type        string           `json:"type"`
	Transport   string           `json:"tran"`
	Size        uint64           `json:"size"`
	ReadOnly    *bool            `json:"ro"`
	Removable   *bool            `json:"rm"`
	Model       string           `json:"model"`
	Serial      string           `json:"serial"`
	WWN         string           `json:"wwn"`
	Mountpoints []string         `json:"mountpoints"`
	Filesystem  string           `json:"fstype"`
	UUID        string           `json:"uuid"`
	Children    []zfsBlockDevice `json:"children"`
}

func readZFSPoolDisks(ctx context.Context, selected map[string]bool) (ZFSPoolCandidates, error) {
	return readStorageCandidateDisks(ctx, selected, false)
}

func readStorageCandidateDisks(ctx context.Context, selected map[string]bool, allowBootIdentity bool) (ZFSPoolCandidates, error) {
	list, err := exec.LookPath("lsblk")
	if err != nil {
		return ZFSPoolCandidates{}, ErrZFSPoolCreateUnsupported
	}
	wipefs, err := exec.LookPath("wipefs")
	if err != nil {
		return ZFSPoolCandidates{}, ErrZFSPoolCreateUnsupported
	}
	data, err := runZFSQuery(ctx, 5*time.Second, list, "--json", "--bytes", "--tree=KNAME",
		"--output", "KNAME,PATH,MAJ:MIN,TYPE,TRAN,SIZE,RO,RM,MODEL,SERIAL,WWN,MOUNTPOINTS")
	var inventory struct {
		Devices []zfsBlockDevice `json:"blockdevices"`
	}
	if err != nil || json.Unmarshal(data, &inventory) != nil || inventory.Devices == nil {
		return ZFSPoolCandidates{}, ErrZFSUnavailable
	}
	links, err := diskIDLinks()
	if err != nil {
		return ZFSPoolCandidates{}, ErrZFSUnavailable
	}
	var bootID string
	if allowBootIdentity {
		bootID = readBlockValue("/proc/sys/kernel/random/boot_id")
		if !localDatastoreUUID.MatchString(bootID) {
			return ZFSPoolCandidates{}, ErrLocalDatastoreUnconfirmed
		}
	}
	counts := make(map[string]int)
	for _, block := range inventory.Devices {
		if block.Type == "disk" {
			counts[block.unitIdentity()]++
		}
	}
	result := ZFSPoolCandidates{Disks: []ZFSPoolDisk{}}
	blocks := make([]zfsBlockDevice, 0, len(inventory.Devices))
	seen := make(map[string]bool)
	for _, block := range inventory.Devices {
		if block.Type != "disk" || block.Path != "/dev/"+block.KName || !zfsKernelDevice.MatchString(block.Path) || seen[block.Path] {
			continue
		}
		seen[block.Path] = true
		link := links[block.Path]
		identity := link
		if identity == "" {
			identity = block.Path
		}
		id := zfsDiskHash("zfs-disk", identity)
		if selected != nil && !selected[id] {
			continue
		}
		model, serial := strings.TrimSpace(block.Model), strings.TrimSpace(block.Serial)
		if !safeZFSDiskLabel(model) {
			model = ""
		}
		if !safeZFSDiskLabel(serial) {
			serial = ""
		}
		disk := ZFSPoolDisk{ZFSPoolDiskRef: ZFSPoolDiskRef{ID: id, Revision: zfsDiskHash(id, "unverified")},
			Device: block.Path, ByID: link, Model: model, Serial: serial, SizeBytes: block.Size}
		disk.Blocked = block.createDisposition(link)
		if disk.Blocked == "unstable" && allowBootIdentity && link == "" && block.unitIdentity() == "" {
			disk.Blocked = ""
		}
		if disk.Blocked == "" && block.unitIdentity() != "" && counts[block.unitIdentity()] > 1 {
			disk.Blocked = "identity_conflict"
		}
		result.Disks = append(result.Disks, disk)
		blocks = append(blocks, block)
	}
	jobs := make(chan int)
	var workers sync.WaitGroup
	for range min(6, len(result.Disks)) {
		workers.Go(func() {
			for index := range jobs {
				disk := &result.Disks[index]
				if disk.Blocked == "" {
					checkZFSPoolDisk(ctx, wipefs, blocks[index], disk, bootID)
				}
			}
		})
	}
dispatch:
	for index := range result.Disks {
		select {
		case <-ctx.Done():
			break dispatch
		case jobs <- index:
		}
	}
	close(jobs)
	workers.Wait()
	if ctx.Err() != nil || !result.valid(!allowBootIdentity) {
		return ZFSPoolCandidates{}, ErrZFSUnavailable
	}
	slices.SortFunc(result.Disks, func(a, b ZFSPoolDisk) int { return strings.Compare(a.Device, b.Device) })
	return result, nil
}

func (b zfsBlockDevice) unitIdentity() string {
	if id := strings.TrimSpace(b.WWN); id != "" {
		return "wwn:" + id
	}
	if id := strings.TrimSpace(b.Serial); id != "" {
		return "serial:" + strings.TrimSpace(b.Model) + "\x00" + id
	}
	return ""
}

func (b zfsBlockDevice) createDisposition(stable string) string {
	switch {
	case b.ReadOnly == nil || b.Removable == nil || b.MajorMinor == "":
		return "unavailable"
	case *b.ReadOnly:
		return "readonly"
	case *b.Removable:
		return "removable"
	case len(b.Children) != 0 || slices.ContainsFunc(b.Mountpoints, func(path string) bool { return path != "" }):
		return "in_use"
	case b.Size < minZFSPoolDiskSize:
		return "too_small"
	case b.Transport == "iscsi" || b.Transport == "fc" || b.Transport == "fcoe" || b.Transport == "srp":
		return "nonlocal"
	case b.unitIdentity() == "" || !zfsDeviceLink.MatchString(stable):
		return "unstable"
	default:
		return ""
	}
}

func checkZFSPoolDisk(ctx context.Context, wipefs string, block zfsBlockDevice, disk *ZFSPoolDisk, bootID string) {
	sysfs := filepath.Join("/sys/class/block", block.KName)
	sysDevice, err := filepath.EvalSymlinks(sysfs)
	if err != nil {
		disk.Blocked = "unavailable"
		return
	}
	if strings.HasPrefix(sysDevice, "/sys/devices/virtual/") {
		disk.Blocked = "nonlocal"
		return
	}
	holders, err := os.ReadDir(filepath.Join(sysfs, "holders"))
	if err != nil {
		disk.Blocked = "unavailable"
		return
	}
	if len(holders) != 0 {
		disk.Blocked = "in_use"
		return
	}
	sequence, ok := zfsDiskSequence(sysfs)
	if !ok {
		disk.Blocked = "unstable"
		return
	}
	fd, err := unix.Open(block.Path, unix.O_EXCL|unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if errors.Is(err, unix.EBUSY) {
		disk.Blocked = "in_use"
		return
	}
	if err != nil {
		disk.Blocked = "unavailable"
		return
	}
	deviceFile := os.NewFile(uintptr(fd), block.Path)
	defer deviceFile.Close()
	var device unix.Stat_t
	if err := unix.Fstat(fd, &device); err != nil || device.Mode&unix.S_IFMT != unix.S_IFBLK ||
		fmt.Sprintf("%d:%d", unix.Major(device.Rdev), unix.Minor(device.Rdev)) != block.MajorMinor {
		disk.Blocked = "unavailable"
		return
	}
	signatures, err := probeBlockSignatures(ctx, wipefs, deviceFile)
	if err != nil {
		disk.Blocked = "unavailable"
		return
	}
	currentSequence, ok := zfsDiskSequence(sysfs)
	if !ok || currentSequence != sequence || !storageCandidateLinkMatches(*disk) {
		disk.Blocked = "unstable"
		return
	}
	disk.majorMinor, disk.sequence = block.MajorMinor, sequence
	identity := []string{disk.ID, block.unitIdentity(), block.MajorMinor, sequence, fmt.Sprint(block.Size)}
	if disk.ByID == "" {
		identity = append(identity, bootID)
	}
	disk.Revision = zfsDiskHash(identity...)
	if len(signatures) > 0 {
		disk.Blocked = "signature"
	}
}

func storageCandidateLinkMatches(disk ZFSPoolDisk) bool {
	if disk.ByID == "" {
		return true
	}
	current, err := filepath.EvalSymlinks(disk.ByID)
	return err == nil && current == disk.Device
}

// Probe the pinned block device without erasing any signatures.
func probeBlockSignatures(ctx context.Context, wipefs string, device *os.File) ([]string, error) {
	probe, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probe, wipefs, "--no-act", "--json", "--output", "TYPE", "--", "/proc/self/fd/3")
	cmd.ExtraFiles = []*os.File{device}
	cmd.WaitDelay = time.Second
	output, err := cmd.Output()
	var content struct {
		Signatures []struct {
			Type string `json:"type"`
		} `json:"signatures"`
	}
	if err != nil || json.Unmarshal(output, &content) != nil || content.Signatures == nil {
		return nil, errors.Join(ErrZFSUnavailable, err)
	}
	types := make([]string, len(content.Signatures))
	for i, signature := range content.Signatures {
		types[i] = signature.Type
	}
	return types, nil
}

func zfsDiskSequence(sysfs string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(sysfs, "diskseq"))
	sequence := strings.TrimSpace(string(data))
	return sequence, err == nil && ValidZFSGUID(sequence)
}

func diskIDLinks() (map[string]string, error) {
	const byID = "/dev/disk/by-id"
	links := make(map[string]string)
	entries, err := os.ReadDir(byID)
	if errors.Is(err, os.ErrNotExist) {
		return links, nil
	}
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		path := filepath.Join(byID, entry.Name())
		if entry.Type()&os.ModeSymlink == 0 || !zfsDeviceLink.MatchString(path) || diskIDPriority(entry.Name()) == 0 {
			continue
		}
		target, err := filepath.EvalSymlinks(path)
		if err != nil || !zfsKernelDevice.MatchString(target) {
			continue
		}
		if current := links[target]; current == "" || diskIDPriority(entry.Name()) > diskIDPriority(filepath.Base(current)) {
			links[target] = path
		}
	}
	return links, nil
}

func diskIDPriority(name string) int {
	switch {
	case strings.HasPrefix(name, "wwn-"), strings.HasPrefix(name, "nvme-eui."), strings.HasPrefix(name, "nvme-uuid."):
		return 2
	case strings.HasPrefix(name, "ata-"), strings.HasPrefix(name, "nvme-"), strings.HasPrefix(name, "scsi-"),
		strings.HasPrefix(name, "virtio-"), strings.HasPrefix(name, "usb-"):
		return 1
	default:
		return 0
	}
}

func zfsDiskHash(parts ...string) string {
	hash := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(hash[:])
}
