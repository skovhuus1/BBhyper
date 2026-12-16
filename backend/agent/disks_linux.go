package agent

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"virtualization-platform/storage-engine"
)

type linuxBlockDevice struct {
	KName    string             `json:"kname"`
	Path     string             `json:"path"`
	Type     string             `json:"type"`
	Model    string             `json:"model"`
	Serial   string             `json:"serial"`
	WWN      string             `json:"wwn"`
	Trans    string             `json:"tran"`
	HCTL     string             `json:"hctl"`
	Size     uint64             `json:"size"`
	Children []linuxBlockDevice `json:"children"`
}

type smartTarget struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Protocol string `json:"protocol"`
}

var raidSmartType = regexp.MustCompile(`^(?:megaraid|aacraid|cciss|3ware|areca|sssraid|mpi3mr),[0-9]+(?:,[0-9]+)*$`)

func readDisks(ctx context.Context) ([]Disk, error) {
	discover, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	data, err := exec.CommandContext(discover, "/usr/bin/lsblk", "--json", "--bytes", "--tree=KNAME",
		"--output", "KNAME,PATH,TYPE,MODEL,SERIAL,WWN,TRAN,HCTL,SIZE").Output()
	if err != nil {
		return nil, err
	}
	var found struct {
		Devices []linuxBlockDevice `json:"blockdevices"`
	}
	if err := json.Unmarshal(data, &found); err != nil || found.Devices == nil {
		return nil, fmt.Errorf("invalid Linux block inventory: %w", ErrProtocol)
	}

	disks := make([]Disk, 0, len(found.Devices))
	targets := make([]smartTarget, 0, len(found.Devices))
	byPath := diskPaths()
	seen := make(map[string]int)
	for _, device := range found.Devices {
		if device.Type != "disk" || !devicePath(device.Path) || filepath.Base(device.KName) != device.KName {
			continue
		}
		block := filepath.Join("/sys/class/block", device.KName)
		identity, err := filepath.EvalSymlinks(block)
		if err != nil || strings.HasPrefix(identity, "/sys/devices/virtual/") || logicalRAIDDevice(block, device.HCTL) ||
			storage.IsMultipathMember(device.KName) {
			continue
		}
		disk := Disk{Device: device.Path, Model: diskLabel(device.Model), Serial: diskLabel(device.Serial),
			WWN: diskLabel(device.WWN), Transport: diskLabel(device.Trans), Path: byPath[device.Path],
			SizeBytes: device.Size, Arrays: raidArrays(device.Children)}
		disk.Slot, disk.SlotFault = enclosureSlot(block)
		if device.Path == "/dev/"+device.KName {
			disk.blockSequences = map[string]string{device.KName: metricFile(filepath.Join(block, "diskseq"))}
		}
		if controller, pciPath := nvmeController(block); controller != "" {
			// Linux exposes one block device per namespace and SMART for the controller.
			disk.Device, disk.Path, disk.WWN = controller, pciPath, ""
			disk.Namespaces = []string{device.Path}
			identity = pciPath + "\x00" + disk.Serial
		} else if disk.WWN != "" {
			identity = disk.WWN
		} else if disk.Path != "" {
			identity = disk.Path + "\x00" + disk.Serial
		}
		disk.ID = diskKey("block", identity)
		if index, exists := seen[disk.ID]; exists {
			previous := &disks[index]
			previous.Arrays = mergeDiskPaths(previous.Arrays, disk.Arrays...)
			if len(disk.Namespaces) > 0 && !slices.Contains(previous.Namespaces, device.Path) {
				previous.Namespaces = mergeDiskPaths(previous.Namespaces, device.Path)
				previous.SizeBytes += min(math.MaxUint64-previous.SizeBytes, disk.SizeBytes)
				if previous.blockSequences != nil {
					for name, sequence := range disk.blockSequences {
						previous.blockSequences[name] = sequence
					}
				}
			}
			continue
		}
		seen[disk.ID] = len(disks)
		disks, targets = append(disks, disk), append(targets, smartTarget{Name: disk.Device})
	}

	if _, err := os.Stat("/usr/sbin/smartctl"); err != nil {
		disks = stableDiskInventory("/sys/class/block", disks)
		matchEnclosures("/sys/class/enclosure", disks)
		return disks, nil
	}
	for _, target := range smartTargets(ctx) {
		if !raidSmartType.MatchString(target.Type) || !devicePath(target.Name) {
			continue
		}
		disk := Disk{ID: diskKey(target.Name, target.Type), Device: target.Name, Transport: diskLabel(target.Protocol),
			Controller: diskLabel(target.Name + " (" + target.Type + ")")}
		if _, exists := seen[disk.ID]; exists {
			continue
		}
		seen[disk.ID] = len(disks)
		disks, targets = append(disks, disk), append(targets, target)
	}

	queue := make(chan int)
	var workers sync.WaitGroup
	for range min(6, len(disks)) {
		workers.Go(func() {
			for index := range queue {
				probeSMART(ctx, targets[index], &disks[index])
			}
		})
	}
probeLoop:
	for i := range disks {
		select {
		case queue <- i:
		case <-ctx.Done():
			break probeLoop
		}
	}
	close(queue)
	workers.Wait()
	// Revalidate after the whole scan: earlier probes can finish minutes
	// before the last disk, and the same device name may have been reused.
	disks = stableDiskInventory("/sys/class/block", disks)
	matchEnclosures("/sys/class/enclosure", disks)
	return disks, nil
}

func stableDiskInventory(root string, disks []Disk) []Disk {
	return slices.DeleteFunc(disks, func(d Disk) bool {
		for name, sequence := range d.blockSequences {
			if sequence != "" && metricFile(filepath.Join(root, name, "diskseq")) != sequence {
				return true
			}
		}
		return false
	})
}

func diskLabel(value string) string {
	value = strings.TrimSpace(value)
	if !validLabel(value, 256) {
		return ""
	}
	return value
}

func devicePath(path string) bool {
	return strings.HasPrefix(path, "/dev/") && filepath.Clean(path) == path && validLabel(path, 256)
}

func diskKey(scope, identifier string) string {
	hash := sha256.Sum256([]byte(scope + "\x00" + identifier))
	return hex.EncodeToString(hash[:])
}

func diskPaths() map[string]string {
	const directory = "/dev/disk/by-path"
	result := make(map[string]string)
	entries, _ := os.ReadDir(directory)
	for _, entry := range entries {
		link := filepath.Join(directory, entry.Name())
		if target, err := filepath.EvalSymlinks(link); err == nil && result[target] == "" {
			result[target] = diskLabel(entry.Name())
		}
	}
	return result
}

func nvmeController(block string) (device, pciPath string) {
	parent, err := filepath.EvalSymlinks(filepath.Join(block, "device"))
	if err != nil || filepath.Base(filepath.Dir(parent)) != "nvme" {
		return "", ""
	}
	if transport, err := os.ReadFile(filepath.Join(parent, "transport")); err != nil || strings.TrimSpace(string(transport)) != "pcie" {
		return "", ""
	}
	return "/dev/" + filepath.Base(parent), "pci-" + filepath.Base(filepath.Dir(filepath.Dir(parent)))
}

func enclosureStatus(dir string) *bool {
	switch metricFile(filepath.Join(dir, "status")) {
	case "critical", "non-critical", "unrecoverable":
		return new(true)
	case "OK":
		return new(false)
	}
	return nil
}

func enclosureSlot(block string) (string, *bool) {
	entries, _ := filepath.Glob(filepath.Join(block, "device", "enclosure_device:*"))
	if len(entries) != 1 {
		return "", nil
	}
	target, err := filepath.EvalSymlinks(entries[0])
	if err != nil {
		return "", nil
	}
	slot := metricFile(filepath.Join(target, "slot"))
	if _, err := strconv.ParseUint(slot, 10, 16); err != nil {
		return "", nil
	}
	name := diskLabel(filepath.Base(filepath.Dir(target)) + " / " + slot)
	if name == "" {
		return "", nil
	}
	return name, enclosureStatus(target)
}

func logicalRAIDDevice(block, hctl string) bool {
	if level, err := os.ReadFile(filepath.Join(block, "device", "raid_level")); err == nil {
		return strings.HasPrefix(strings.TrimSpace(string(level)), "RAID ")
	}
	address := strings.Split(hctl, ":")
	if len(address) != 4 {
		return false
	}
	host, hostErr := strconv.ParseUint(address[0], 10, 32)
	channel, channelErr := strconv.ParseUint(address[1], 10, 32)
	if hostErr != nil || channelErr != nil || channel < 2 {
		return false
	}
	// The megaraid_sas driver reserves channels 0 and 1 for physical disks.
	driver, err := os.ReadFile(fmt.Sprintf("/sys/class/scsi_host/host%d/proc_name", host))
	return err == nil && strings.TrimSpace(string(driver)) == "megaraid_sas"
}

func raidArrays(children []linuxBlockDevice) []string {
	var arrays []string
	for _, child := range children {
		if strings.HasPrefix(child.Type, "raid") && devicePath(child.Path) {
			arrays = append(arrays, child.Path)
		}
		arrays = append(arrays, raidArrays(child.Children)...)
	}
	return mergeDiskPaths(nil, arrays...)
}

func mergeDiskPaths(arrays []string, added ...string) []string {
	arrays = append(arrays, added...)
	slices.Sort(arrays)
	return slices.Compact(arrays)
}

func smartTargets(ctx context.Context) []smartTarget {
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	data, _ := exec.CommandContext(ctx, "/usr/sbin/smartctl", "--scan", "--json=c").Output()
	var result struct {
		Devices []smartTarget `json:"devices"`
	}
	if json.Unmarshal(data, &result) != nil {
		return nil
	}
	return result.Devices
}

func probeSMART(ctx context.Context, target smartTarget, disk *Disk) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	args := []string{"--info", "--health", "--nocheck=standby,3", "--json=c"}
	if target.Type != "" {
		args = append(args, "--device="+target.Type)
	}
	// smartctl also exits nonzero when the disk explicitly reports a failure.
	data, _ := exec.CommandContext(ctx, "/usr/sbin/smartctl", append(args, target.Name)...).Output()
	applySMARTReport(data, disk)
}

func applySMARTReport(data []byte, disk *Disk) {
	var report struct {
		Model        string `json:"model_name"`
		Product      string `json:"product"`
		Serial       string `json:"serial_number"`
		NVMeCapacity uint64 `json:"nvme_total_capacity"`
		Health       struct {
			Passed *bool `json:"passed"`
		} `json:"smart_status"`
		Capacity struct {
			Bytes uint64 `json:"bytes"`
		} `json:"user_capacity"`
	}
	if json.Unmarshal(data, &report) != nil {
		return
	}
	if serial := diskLabel(report.Serial); serial != "" && disk.Serial != "" && serial != disk.Serial {
		disk.SMART = nil
		return
	}
	if model := diskLabel(report.Model); model != "" {
		disk.Model = model
	} else if product := diskLabel(report.Product); disk.Model == "" && product != "" {
		disk.Model = product
	}
	if serial := diskLabel(report.Serial); serial != "" {
		wasMissing := disk.Serial == ""
		disk.Serial = serial
		// A controller index identifies a probe position, not the physical
		// member. A replacement must not acknowledge the old drive's incident.
		if disk.Controller != "" {
			disk.ID = diskKey(disk.Controller, serial)
		} else if wasMissing && disk.WWN == "" && disk.Path != "" {
			// lsblk may run before udev has supplied the serial. Use
			// the same identity as a later complete kernel inventory.
			disk.ID = diskKey("block", disk.Path+"\x00"+serial)
		}
	}
	if disk.SizeBytes == 0 {
		disk.SizeBytes = report.Capacity.Bytes
	}
	if len(disk.Namespaces) > 0 && report.NVMeCapacity > 0 {
		disk.SizeBytes = report.NVMeCapacity
	}
	disk.SMART = report.Health.Passed
}

// SES can expose a slot for a physical SCSI member even if Linux has only a
// logical block device for the array. Never infer a slot from controller order.
func matchEnclosures(root string, disks []Disk) {
	type bay struct {
		name  string
		fault *bool
	}
	bySerial := map[string]bay{}
	counts := map[string]int{}
	for _, disk := range disks {
		counts[disk.Serial]++
	}
	entries, _ := filepath.Glob(filepath.Join(root, "*", "*", "slot"))
	for _, file := range entries {
		dir := filepath.Dir(file)
		slot := metricFile(file)
		if _, err := strconv.ParseUint(slot, 10, 16); err != nil {
			continue
		}
		slot = diskLabel(filepath.Base(filepath.Dir(dir)) + " / " + slot)
		if slot == "" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, "device", "vpd_pg80"))
		if err != nil || len(raw) < 5 || raw[1] != 0x80 || int(binary.BigEndian.Uint16(raw[2:4])) != len(raw)-4 {
			continue
		}
		serial := diskLabel(string(raw[4:]))
		if serial == "" || counts[serial] != 1 {
			continue
		}
		if _, exists := bySerial[serial]; exists {
			bySerial[serial] = bay{}
			continue
		}
		b := bay{name: slot, fault: enclosureStatus(dir)}
		bySerial[serial] = b
	}
	for i := range disks {
		d := &disks[i]
		b := bySerial[d.Serial]
		if b.name == "" || d.Slot != "" && d.Slot != b.name {
			continue
		}
		d.Slot = b.name
		d.SlotFault = b.fault
	}
}
