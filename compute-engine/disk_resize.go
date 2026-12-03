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
	ErrDiskResizeUnsupported = errors.New("the system disk layout does not support online growth")
	ErrDiskResizeRunning     = errors.New("online growth requires a running VM")
	ErrDiskResizeSize        = errors.New("the requested capacity must extend the system disk")
	ErrDiskResizeUnverified  = errors.New("the new disk capacity could not be verified")
)

func ValidDiskGiB(size uint64) bool { return size > 0 && size <= math.MaxInt64>>30 }

type diskImage struct {
	Format          string            `json:"format"`
	VirtualSize     uint64            `json:"virtual-size"`
	BackingFilename string            `json:"backing-filename"`
	Snapshots       []json.RawMessage `json:"snapshots"`
	Encrypted       bool              `json:"encrypted"`
	FormatSpecific  struct {
		Data struct {
			DataFile string `json:"data-file"`
			Corrupt  bool   `json:"corrupt"`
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
		err = resizeLiveDisk(ctx, SocketPath(d.ID), path, d.SystemDiskBytes(), targetGiB<<30)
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
	switch state {
	case "running":
		if err := withMonitor(ctx, socket, func(monitor *qmp) error {
			ready, err := inspectLiveDiskForGrowth(monitor, zfsSystemDiskPath, d.SystemDiskBytes(), target)
			if err != nil || ready {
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
	return resizeLiveDisk(ctx, socket, zfsSystemDiskPath, d.SystemDiskBytes(), target)
}

func growManagedZFSVolume(ctx context.Context, d Definition, target uint64) error {
	if d.StoragePolicy.Valid() {
		_, err := storage.GrowVMVolumeForPolicy(ctx, d.ID, d.ZFSVolume, d.SystemDiskBytes(), target, d.StoragePolicy.Constraints)
		return err
	}
	_, err := storage.GrowVMVolume(ctx, d.ID, d.ZFSVolume, d.SystemDiskBytes(), target)
	return err
}

func resizeLiveDisk(ctx context.Context, socket, path string, current, target uint64) error {
	if target <= current {
		return ErrDiskResizeSize
	}
	return withMonitor(ctx, socket, func(monitor *qmp) error {
		ready, err := inspectLiveDiskForGrowth(monitor, path, current, target)
		if err != nil || ready {
			return err
		}
		if err := ensureNoBlockJobs(monitor); err != nil {
			return err
		}
		if err := monitor.callWith("block_resize", map[string]any{"node-name": systemDiskNode, "size": target}, nil); err != nil {
			return err
		}
		image, err := liveSystemDisk(monitor, path)
		if err != nil {
			return err
		}
		if image.VirtualSize != target {
			return ErrDiskResizeUnverified
		}
		return nil
	})
}

func inspectLiveDiskForGrowth(monitor *qmp, path string, current, target uint64) (bool, error) {
	var status Status
	if err := monitor.call("query-status", &status); err != nil {
		return false, err
	}
	if !status.Running || status.State != "running" {
		return false, ErrDiskResizeRunning
	}
	image, err := liveSystemDisk(monitor, path)
	if err != nil {
		return false, err
	}
	if image.VirtualSize < current {
		return false, ErrDiskResizeUnsupported
	}
	if image.VirtualSize > target {
		return false, ErrDiskResizeSize
	}
	return image.VirtualSize == target, nil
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

func liveSystemDisk(monitor *qmp, path string) (diskImage, error) {
	_, medium, err := managedSystemDisk(monitor, path)
	if errors.Is(err, errSystemDiskUnmatched) {
		return diskImage{}, ErrDiskResizeUnsupported
	}
	if err != nil {
		return diskImage{}, err
	}
	if medium.Encrypted || medium.BackingDepth != 0 {
		return diskImage{}, ErrDiskResizeUnsupported
	}
	if path == zfsSystemDiskPath {
		if medium.Image.Format == "raw" && medium.Image.VirtualSize > 0 && medium.Image.BackingFilename == "" {
			return medium.Image, nil
		}
		return diskImage{}, ErrDiskResizeUnsupported
	}
	if !medium.Image.supportsGrowth() {
		return diskImage{}, ErrDiskResizeUnsupported
	}
	return medium.Image, nil
}

var errSystemDiskUnmatched = errors.New("QEMU does not expose the expected managed system disk")

func managedSystemDisk(monitor *qmp, path string) (string, systemDiskMedium, error) {
	driver := "qcow2"
	if path == zfsSystemDiskPath {
		driver = "raw"
	}
	var devices []struct {
		QDev      string            `json:"qdev"`
		Removable bool              `json:"removable"`
		Inserted  *systemDiskMedium `json:"inserted"`
	}
	if err := monitor.call("query-block", &devices); err != nil {
		return "", systemDiskMedium{}, err
	}
	for _, device := range devices {
		medium := device.Inserted
		if medium == nil || medium.Name != systemDiskNode {
			continue
		}
		if device.QDev == "" || device.Removable || medium.ReadOnly || medium.File != path || medium.Driver != driver {
			break
		}
		return device.QDev, *medium, nil
	}
	return "", systemDiskMedium{}, errSystemDiskUnmatched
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
