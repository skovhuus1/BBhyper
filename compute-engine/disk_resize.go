package compute

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"

	"virtualization-platform/storage-engine"
)

var (
	ErrDiskResizeUnsupported    = errors.New("the system disk layout does not support online growth")
	ErrDiskResizeRunning        = errors.New("online growth requires a running VM")
	ErrDiskResizeSize           = errors.New("the requested capacity must extend the system disk")
	ErrDiskResizeUnverified     = errors.New("the new disk capacity could not be verified")
	ErrDiskResizeExternalBitmap = errors.New("an inconsistent external bitmap prevents disk growth")
)

func ValidDiskGiB(size uint64) bool { return size > 0 && size <= math.MaxInt64>>30 }

type qcow2DiskBitmap struct {
	Name        string   `json:"name"`
	Flags       []string `json:"flags"`
	Granularity uint64   `json:"granularity"`
}

type diskImage struct {
	Format          string            `json:"format"`
	VirtualSize     uint64            `json:"virtual-size"`
	BackingFilename string            `json:"backing-filename"`
	Snapshots       []json.RawMessage `json:"snapshots"`
	Encrypted       bool              `json:"encrypted"`
	FormatSpecific  struct {
		Data struct {
			DataFile string            `json:"data-file"`
			Corrupt  bool              `json:"corrupt"`
			Bitmaps  []qcow2DiskBitmap `json:"bitmaps"`
			Extents  []struct {
				Filename string `json:"filename"`
			} `json:"extents"`
		} `json:"data"`
	} `json:"format-specific"`
}

func (image diskImage) supportsGrowth() bool {
	return image.Format == "qcow2" && image.VirtualSize > 0 &&
		image.BackingFilename == "" && len(image.Snapshots) == 0 && !image.Encrypted &&
		image.FormatSpecific.Data.DataFile == "" && !image.FormatSpecific.Data.Corrupt
}

// ResizeSystemDisk is called while the host holds the exclusive definition lock.
func ResizeSystemDisk(ctx context.Context, d Definition, targetGiB uint64) error {
	if err := d.Validate(); err != nil {
		return err
	}
	if err := CheckVMOwnership(ctx, d); err != nil {
		return err
	}
	if !ValidDiskGiB(targetGiB) || targetGiB<<30 <= d.SystemDiskBytes() {
		return ErrDiskResizeSize
	}
	if d.UbuntuAutoinstall && d.FinishedInstallation == (ISOAttachment{}) {
		return ErrDiskResizeUnsupported
	}
	if d.ZFSVolume.Valid() {
		return growZFSSystemDisk(ctx, d, targetGiB<<30)
	}
	if d.SystemDiskStorageID != "" {
		return resizeMountedSystemDisk(ctx, d, targetGiB<<30)
	}
	storage, err := InspectVMState("/var/lib", d.ID)
	if errors.Is(err, ErrVMStateLayout) {
		return ErrDiskResizeUnsupported
	}
	if err != nil {
		return err
	}
	if !storage.Disk {
		return ErrDiskResizeRunning
	}
	state, err := PowerState(ctx, d.ID)
	if err != nil {
		return err
	}
	path := SystemDiskPath(d.ID)
	switch state {
	case "running":
		err = resizeLiveDisk(ctx, SocketPath(d.ID), systemDiskLocation{file: path}, d.SystemDiskBytes(), targetGiB<<30)
	case "stopped", "failed":
		// A retry can verify an already completed growth after the guest stops.
		err = verifyStoppedDiskCapacity(ctx, path, targetGiB<<30)
	default:
		return ErrDiskResizeRunning
	}
	if err != nil {
		return err
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	return file.Sync()
}

func growZFSSystemDisk(ctx context.Context, d Definition, target uint64) error {
	state, err := PowerState(ctx, d.ID)
	if err != nil {
		return err
	}
	socket := SocketPath(d.ID)
	disk := systemDiskLocation{volume: d.ZFSVolume.VolumeGUID}
	switch state {
	case "running":
		if err := withMonitor(ctx, socket, func(monitor *qmp) error {
			medium, err := inspectLiveDiskForGrowth(monitor, disk, d.SystemDiskBytes(), target)
			if err != nil || medium.Image.VirtualSize == target {
				return err
			}
			return ensureNoBlockJobs(monitor)
		}); err != nil {
			return err
		}
	case "stopped", "failed":
		return growStoppedZFSSystemDisk(ctx, d, target)
	default:
		return ErrDiskResizeRunning
	}
	if err := growManagedZFSVolume(ctx, d, target); err != nil {
		return err
	}
	return resizeLiveDisk(ctx, socket, disk, d.SystemDiskBytes(), target)
}

func growManagedZFSVolume(ctx context.Context, d Definition, target uint64) error {
	if d.StoragePolicy.Valid() {
		_, err := storage.GrowVMVolumeForPolicy(ctx, d.ID, d.ZFSVolume, d.SystemDiskBytes(), target, d.StoragePolicy.Constraints)
		return err
	}
	_, err := storage.GrowVMVolume(ctx, d.ID, d.ZFSVolume, d.SystemDiskBytes(), target)
	return err
}

func resizeLiveDisk(ctx context.Context, socket string, disk systemDiskLocation, current, target uint64) error {
	if target <= current {
		return ErrDiskResizeSize
	}
	return withMonitor(ctx, socket, func(monitor *qmp) error {
		medium, err := inspectLiveDiskForGrowth(monitor, disk, current, target)
		if err != nil || medium.Image.VirtualSize == target {
			return err
		}
		if err := ensureNoBlockJobs(monitor); err != nil {
			return err
		}
		if medium.Image.Format == "qcow2" {
			names, err := runtimeResizeBitmapNames(medium.Bitmaps)
			if err != nil {
				return err
			}
			if err := monitor.removeDiskBitmaps(medium.Name, names); err != nil {
				return err
			}
		}
		if err := monitor.callWith("block_resize", map[string]any{"node-name": medium.Name, "size": target}, nil); err != nil {
			return err
		}
		changed, err := liveSystemDisk(monitor, disk)
		if err != nil {
			return err
		}
		if changed.Name != medium.Name || changed.Image.VirtualSize != target {
			return ErrDiskResizeUnverified
		}
		return nil
	})
}

func runtimeResizeBitmapNames(bitmaps []runtimeDiskBitmap) ([]string, error) {
	var names []string
	for _, bitmap := range bitmaps {
		if !bitmap.Persistent {
			continue
		}
		if bitmap.Busy {
			return nil, ErrDiskResizeUnsupported
		}
		if bitmap.Inconsistent {
			if !managedBackupBitmap(bitmap.Name) {
				return nil, ErrDiskResizeExternalBitmap
			}
			names = append(names, bitmap.Name)
		}
	}
	return names, nil
}

func (m *qmp) removeDiskBitmaps(node string, names []string) error {
	if len(names) == 0 {
		return nil
	}
	type bitmapRemoval struct {
		Type string `json:"type"`
		Data struct {
			Node string `json:"node"`
			Name string `json:"name"`
		} `json:"data"`
	}
	request := struct {
		Actions []bitmapRemoval `json:"actions"`
	}{Actions: make([]bitmapRemoval, 0, len(names))}
	for _, name := range names {
		action := bitmapRemoval{Type: "block-dirty-bitmap-remove"}
		action.Data.Node, action.Data.Name = node, name
		request.Actions = append(request.Actions, action)
	}
	return m.callWith("transaction", request, nil)
}

func inspectLiveDiskForGrowth(monitor *qmp, disk systemDiskLocation, current, target uint64) (systemDiskMedium, error) {
	var status Status
	if err := monitor.call("query-status", &status); err != nil {
		return systemDiskMedium{}, err
	}
	if !status.Running || status.State != "running" {
		return systemDiskMedium{}, ErrDiskResizeRunning
	}
	medium, err := liveSystemDisk(monitor, disk)
	if err != nil {
		return systemDiskMedium{}, err
	}
	if medium.Image.VirtualSize < current {
		return systemDiskMedium{}, ErrDiskResizeUnsupported
	}
	if medium.Image.VirtualSize > target {
		return systemDiskMedium{}, ErrDiskResizeSize
	}
	return medium, nil
}

func ensureNoBlockJobs(monitor *qmp) error {
	var jobs []json.RawMessage
	if err := monitor.call("query-block-jobs", &jobs); err != nil {
		return err
	}
	if len(jobs) > 0 {
		return ErrDiskResizeUnsupported
	}
	return nil
}

type systemDiskMedium struct {
	blockMedium
	Driver       string    `json:"drv"`
	BackingDepth int       `json:"backing_file_depth"`
	Encrypted    bool      `json:"encrypted"`
	Image        diskImage `json:"image"`
	diskThrottle
}

func liveSystemDisk(monitor *qmp, disk systemDiskLocation) (systemDiskMedium, error) {
	_, medium, err := managedSystemDisk(monitor, disk)
	if errors.Is(err, errSystemDiskUnmatched) {
		return systemDiskMedium{}, ErrDiskResizeUnsupported
	}
	if err != nil {
		return systemDiskMedium{}, err
	}
	if medium.Encrypted || medium.BackingDepth != 0 {
		return systemDiskMedium{}, ErrDiskResizeUnsupported
	}
	if disk.volume != "" {
		if medium.Image.Format == "raw" && medium.Image.VirtualSize > 0 && medium.Image.BackingFilename == "" {
			return medium, nil
		}
		return systemDiskMedium{}, ErrDiskResizeUnsupported
	}
	if !medium.Image.supportsGrowth() {
		return systemDiskMedium{}, ErrDiskResizeUnsupported
	}
	return medium, nil
}

var errSystemDiskUnmatched = errors.New("QEMU does not expose the expected managed system disk")

type systemDiskLocation struct {
	file    string
	volume  string
	mounted string
}

func (d Definition) systemDiskLocation(file string) systemDiskLocation {
	location := systemDiskLocation{file: file, volume: d.ZFSVolume.VolumeGUID}
	if d.SystemDiskStorageID != "" {
		location.mounted = d.systemDiskIdentity()
	}
	return location
}

func managedSystemDisk(monitor *qmp, disk systemDiskLocation) (string, systemDiskMedium, error) {
	var devices []struct {
		QDev      string            `json:"qdev"`
		Removable bool              `json:"removable"`
		Inserted  *systemDiskMedium `json:"inserted"`
	}
	if err := monitor.call("query-block", &devices); err != nil {
		return "", systemDiskMedium{}, err
	}
	var qdev string
	var attached systemDiskMedium
	for _, device := range devices {
		medium := device.Inserted
		if !isSystemDiskDevice(device.QDev) {
			continue
		}
		if qdev != "" || medium == nil || medium.Name == "" || device.Removable || medium.ReadOnly {
			return "", systemDiskMedium{}, errSystemDiskUnmatched
		}
		matched, err := disk.matches(monitor, *medium)
		if err != nil {
			return "", systemDiskMedium{}, err
		}
		if !matched {
			return "", systemDiskMedium{}, errSystemDiskUnmatched
		}
		qdev, attached = device.QDev, *medium
	}
	if qdev == "" {
		return "", systemDiskMedium{}, errSystemDiskUnmatched
	}
	return qdev, attached, nil
}

func (disk systemDiskLocation) matches(monitor *qmp, medium systemDiskMedium) (bool, error) {
	identity, format := disk.volume, "raw"
	if disk.mounted != "" {
		identity, format = disk.mounted, "qcow2"
		if medium.Name != systemDiskNode && !validDiskMirrorNode(medium.Name) {
			return false, nil
		}
	}
	if identity == "" {
		return medium.Name == systemDiskNode && medium.File == disk.file && medium.Driver == "qcow2", nil
	}
	if medium.Driver != format {
		return false, nil
	}
	var set int
	switch medium.File {
	case zfsSystemDiskPath:
		set = zfsSystemDiskFDSet
	case mirrorSpareDiskPath:
		set = mirrorSpareFDSet
	default:
		return false, nil
	}
	fds, present, err := monitor.fdSet(set)
	return present && len(fds) == 1 && fds[0].Opaque == identity, err
}

func verifyStoppedDiskCapacity(ctx context.Context, path string, target uint64) error {
	output, err := exec.CommandContext(ctx, imageTool, "info", "-f", "qcow2", "--output=json", path).Output()
	if err != nil {
		return err
	}
	var image diskImage
	if err := json.Unmarshal(output, &image); err != nil {
		return err
	}
	if !image.supportsGrowth() {
		return ErrDiskResizeUnsupported
	}
	if image.VirtualSize != target {
		return ErrDiskResizeRunning
	}
	return nil
}
