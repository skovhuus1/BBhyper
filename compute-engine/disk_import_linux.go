package compute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/unix"
)

const (
	diskConverter = "/usr/bin/bwrap"
	importSource  = "/proc/self/fd/3"
	importTarget  = "/proc/self/fd/4"
)

// ConvertDisk reads a standalone image and publishes an independent QCOW2 file.
// The destination must be new. A caller can retry an interrupted conversion
// without picking up an unfinished image at the requested destination.
func ConvertDisk(ctx context.Context, sourcePath, sourceFormat, targetPath string) (DiskConversion, error) {
	driver, err := diskImportDriver(sourceFormat)
	if err != nil {
		return DiskConversion{}, err
	}
	if !filepath.IsAbs(sourcePath) || !filepath.IsAbs(targetPath) || filepath.Ext(targetPath) != ".qcow2" {
		return DiskConversion{}, errors.New("use absolute disk paths and a .qcow2 destination")
	}

	fd, err := unix.Open(sourcePath, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return DiskConversion{}, fmt.Errorf("open source disk: %w", err)
	}
	source := os.NewFile(uintptr(fd), sourcePath)
	defer source.Close()
	var before unix.Stat_t
	if err := unix.Fstat(fd, &before); err != nil {
		return DiskConversion{}, err
	}
	if before.Mode&unix.S_IFMT != unix.S_IFREG || before.Size <= 0 {
		return DiskConversion{}, errors.New("the source disk must be a non-empty regular file")
	}

	directory, name := filepath.Split(targetPath)
	root, err := os.OpenRoot(directory)
	if err != nil {
		return DiskConversion{}, err
	}
	defer root.Close()
	if _, err := root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = os.ErrExist
		}
		return DiskConversion{}, fmt.Errorf("destination disk: %w", err)
	}
	files := []*os.File{source}
	input, err := inspectImportDisk(ctx, files, driver, importSource)
	if err != nil {
		return DiskConversion{}, err
	}
	if driver == "raw" && input.VirtualSize != uint64(before.Size) {
		return DiskConversion{}, errors.New("the RAW source size must match its virtual disk capacity")
	}
	measured, err := runDiskImport(ctx, files, "measure", "--output=json", "-f", driver, "-O", "qcow2", importSource)
	if err != nil {
		return DiskConversion{}, err
	}
	required, err := parseDiskMeasurement(measured)
	if err != nil {
		return DiskConversion{}, err
	}
	dir, err := root.Open(".")
	if err != nil {
		return DiskConversion{}, err
	}
	defer dir.Close()
	dirPath := "/proc/self/fd/" + strconv.FormatUint(uint64(dir.Fd()), 10)
	if err := checkDiskCapacity(dirPath, required); err != nil {
		return DiskConversion{}, err
	}
	// Linux discards an unnamed file on process exit unless it has been published.
	tempFD, err := unix.Openat(int(dir.Fd()), ".", unix.O_TMPFILE|unix.O_RDWR|unix.O_CLOEXEC, 0600)
	if err != nil {
		return DiskConversion{}, fmt.Errorf("create disk on the destination filesystem: %w", err)
	}
	temp := os.NewFile(uintptr(tempFD), "unpublished conversion")
	defer temp.Close()
	files = append(files, temp)
	if _, err := runDiskImport(ctx, files, "convert", "-f", driver, "-O", "qcow2", importSource, importTarget); err != nil {
		return DiskConversion{}, err
	}
	output, err := inspectImportDisk(ctx, files, "qcow2", importTarget)
	if err != nil {
		return DiskConversion{}, err
	}
	if output.VirtualSize != input.VirtualSize {
		return DiskConversion{}, errors.New("converted disk capacity does not match the source")
	}
	if _, err := runDiskImport(ctx, files, "compare", "-f", driver, "-F", "qcow2", importSource, importTarget); err != nil {
		return DiskConversion{}, err
	}
	var after unix.Stat_t
	if err := unix.Fstat(fd, &after); err != nil {
		return DiskConversion{}, err
	}
	if after.Size != before.Size || after.Mtim != before.Mtim || after.Ctim != before.Ctim {
		return DiskConversion{}, errors.New("the source disk changed during conversion")
	}
	if err := temp.Sync(); err != nil {
		return DiskConversion{}, err
	}
	if err := ctx.Err(); err != nil {
		return DiskConversion{}, err
	}
	tempPath := "/proc/self/fd/" + strconv.Itoa(tempFD)
	if err := unix.Linkat(unix.AT_FDCWD, tempPath, int(dir.Fd()), name, unix.AT_SYMLINK_FOLLOW); err != nil {
		return DiskConversion{}, err
	}
	if err := dir.Sync(); err != nil {
		return DiskConversion{}, err
	}
	return DiskConversion{SourceFormat: sourceFormat, Format: "qcow2", VirtualBytes: output.VirtualSize}, nil
}

func diskImportDriver(format string) (string, error) {
	switch format {
	case "raw", "qcow2", "vhdx", "vmdk":
		return format, nil
	case "vhd":
		return "vpc", nil
	default:
		return "", errors.New("choose raw, qcow2, vhd, vhdx or vmdk")
	}
}

func inspectImportDisk(ctx context.Context, files []*os.File, driver, path string) (diskImage, error) {
	data, err := runDiskImport(ctx, files, "info", "--output=json", "-f", driver, path)
	if err != nil {
		return diskImage{}, err
	}
	var image diskImage
	if err := json.Unmarshal(data, &image); err != nil {
		return diskImage{}, fmt.Errorf("read source disk metadata: %w", err)
	}
	details := image.FormatSpecific.Data
	if image.Format != driver || image.VirtualSize == 0 || image.VirtualSize > math.MaxInt64 ||
		image.BackingFilename != "" || image.Encrypted || len(image.Snapshots) != 0 || details.DataFile != "" || details.Corrupt {
		return diskImage{}, errors.New("disk must be standalone, unencrypted, and free of snapshot dependencies")
	}
	if driver == "vmdk" && (len(details.Extents) != 1 || details.Extents[0].Filename != path) {
		return diskImage{}, errors.New("VMDK must contain a single extent in the source file")
	}
	return image, nil
}

func runDiskImport(ctx context.Context, files []*os.File, arguments ...string) ([]byte, error) {
	args := []string{
		"--unshare-user", "--disable-userns", "--unshare-pid", "--unshare-net", "--unshare-ipc", "--unshare-uts",
		"--die-with-parent", "--new-session", "--cap-drop", "ALL",
		"--clearenv", "--setenv", "LC_ALL", "C", "--chdir", "/",
		"--ro-bind", imageTool, imageTool,
		"--ro-bind", "/usr/lib/x86_64-linux-gnu", "/usr/lib/x86_64-linux-gnu",
		"--ro-bind", "/usr/lib64", "/usr/lib64",
		"--symlink", "usr/lib", "/lib", "--symlink", "usr/lib64", "/lib64",
		"--proc", "/proc", "--dev", "/dev", "--remount-ro", "/", "--", imageTool,
	}
	command := exec.CommandContext(ctx, diskConverter, append(args, arguments...)...)
	command.ExtraFiles = files
	output, err := command.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var failure *exec.ExitError
		if errors.As(err, &failure) {
			return nil, fmt.Errorf("isolated qemu-img %s: %w: %s", arguments[0], err, failure.Stderr)
		}
		return nil, fmt.Errorf("isolated qemu-img %s: %w", arguments[0], err)
	}
	return output, nil
}
