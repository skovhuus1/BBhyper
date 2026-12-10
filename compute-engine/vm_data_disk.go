package compute

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"virtualization-platform/backup-engine"
	"virtualization-platform/network-engine"
)

const (
	MaxVMDataDiskSlots      = backup.MaxDataDisks
	vmDataSCSIController    = "bbh-data-scsi"
	vmDataSCSIControllerQOM = "child<virtio-scsi-pci>"
	firstVMDataDiskFDSet    = 32
)

var (
	ErrVMDataDiskUnsupported = errors.New("the running VM has no compatible data disk controller")
	ErrVMDataDiskInactive    = errors.New("the VM is not running")
	ErrVMDataDiskConflict    = errors.New("the running data disk does not match the saved attachment")
	ErrVMDataDiskPending     = errors.New("the running VM has not confirmed the saved disk")
	ErrVMDataDiskLocalOnly   = errors.New("local data disks are not transferable between cluster hosts")
	ErrVMDataDiskUnavailable = errors.New("the saved data disk could not be opened")
)

// VMDataDisk identifies a managed QCOW2 disk independently of its guest target.
type VMDataDisk struct {
	ID                string `json:"id"`
	Slot              uint8  `json:"slot"`
	SizeGiB           uint64 `json:"sizeGiB"`
	StorageID         string `json:"storageId,omitempty"`
	StorageGeneration string `json:"storageGeneration,omitempty"`
	Disconnected      bool   `json:"disconnected,omitempty"`
	LastResizeID      string `json:"lastResizeId,omitempty"`
}

// VMDataDisks keeps the definition comparable and gives each drive a stable
// SCSI slot across edits, failed requests and starts.
type VMDataDisks [MaxVMDataDiskSlots]VMDataDisk

func (disks VMDataDisks) Valid(vmID string) bool {
	seen := make(map[string]bool)
	for slot, disk := range disks {
		if disk == (VMDataDisk{}) {
			continue
		}
		if !disk.Valid() || disk.Slot != uint8(slot+1) || disk.ID == vmID || seen[disk.ID] {
			return false
		}
		seen[disk.ID] = true
	}
	return true
}

func (d VMDataDisk) Valid() bool {
	return ValidID(d.ID) && d.Slot >= 1 && d.Slot <= MaxVMDataDiskSlots && ValidDiskGiB(d.SizeGiB) &&
		(d.LastResizeID == "" || ValidID(d.LastResizeID)) &&
		(d.StorageID == "" || backup.ValidID(d.StorageID)) &&
		(d.StorageGeneration == "" || d.StorageID != "" && ValidMediaDigest(d.StorageGeneration))
}

func (d Definition) HasMountedDataDisks() bool {
	return d.DataDisks.mountedCount() != 0
}

func (disks VMDataDisks) mountedCount() int {
	count := 0
	for _, disk := range disks {
		if disk.StorageID != "" {
			count++
		}
	}
	return count
}

// Boot only uses connected disks. Ownership, backup and cleanup still account
// for all disks, including those omitted from the guest.
func (disks VMDataDisks) bootMountedCount() int {
	count := 0
	for _, disk := range disks {
		if disk.StorageID != "" && !disk.Disconnected {
			count++
		}
	}
	return count
}

func (disks VMDataDisks) hasDisconnected() bool {
	for _, disk := range disks {
		if disk.Disconnected {
			return true
		}
	}
	return false
}

func (d *Definition) setDataDiskConnectionVersion() {
	switch {
	case d.DataDisks.hasDisconnected():
		// An older launcher must reject this definition rather than expose
		// a disk the operator deliberately disconnected.
		d.Version = DisconnectedDataDisksVersion
	case d.Version != DisconnectedDataDisksVersion:
		return
	case d.AdditionalNetworkAdapters != "":
		d.Version = MultipleNetworkAdaptersVersion
	case d.GuestPolicy != (network.GuestPolicy{}):
		d.Version = GuestPolicyVersion
	case d.ZFSVolume.Valid():
		d.Version = ZFSVolumeVersion
	default:
		d.Version = Version
	}
}

func (d VMDataDisk) fileName() string { return backup.DataDiskName(d.ID) }

func (d VMDataDisk) deviceID() string { return fmt.Sprintf("bbh-data-disk-%d", d.Slot) }
func (d VMDataDisk) nodeName() string { return fmt.Sprintf("bbh-data-node-%d", d.Slot) }
func (d VMDataDisk) fdSet() int       { return firstVMDataDiskFDSet + int(d.Slot) - 1 }
func (d VMDataDisk) fdPath() string   { return "/dev/fdset/" + strconv.Itoa(d.fdSet()) }
func (d VMDataDisk) mirrorFDSet() int { return d.fdSet() + MaxVMDataDiskSlots }
func (d VMDataDisk) opaque() string   { return "bbh-data:" + d.ID }

func (d VMDataDisk) blockOptions() (string, error) {
	return fileBlock(d.nodeName(), "qcow2", d.fdPath(), false, false)
}

func (d VMDataDisk) deviceOptions() map[string]any {
	return map[string]any{
		"driver": "scsi-hd", "id": d.deviceID(), "drive": d.nodeName(), "bus": vmDataSCSIController + ".0",
		"channel": 0, "scsi-id": d.Slot, "lun": 0, "serial": d.ID,
		// QEMU defaults the 20-character device identifier to the serial.
		// Supply both so the guest can still read the full disk UUID.
		"device_id": strings.ReplaceAll(d.ID, "-", "")[:20],
	}
}

func addQEMUDataDiskController(args []string) []string {
	return append(args, "-device", "virtio-scsi-pci,id="+vmDataSCSIController+",bus=pcie.0,addr=0x18")
}

func closeVMDataDiskFiles(files []*os.File) {
	for _, file := range files {
		_ = file.Close()
	}
}

// appendQEMUDataDisk attaches the same descriptor and address at cold boot
// that the runtime operation uses. fd indexes the launcher's ExtraFiles.
func appendQEMUDataDisk(args []string, disk VMDataDisk, fd int) ([]string, error) {
	if !disk.Valid() || fd < 3 {
		return nil, ErrVMDataDiskConflict
	}
	descriptor := fmt.Sprintf("fd=%d,set=%d,opaque=%s", fd, disk.fdSet(), disk.opaque())
	return appendQEMUDataDiskPath(append(args, "-add-fd", descriptor), disk, disk.fdPath())
}

func appendQEMUDataDiskPath(args []string, disk VMDataDisk, path string) ([]string, error) {
	block, err := fileBlock(disk.nodeName(), "qcow2", path, false, false)
	if err != nil {
		return nil, err
	}
	device, err := json.Marshal(disk.deviceOptions())
	if err != nil {
		return nil, err
	}
	return append(args, "-blockdev", block, "-device", string(device)), nil
}
