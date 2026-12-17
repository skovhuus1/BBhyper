package compute

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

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
	return convertDisk(ctx, diskImportOrigin{Path: sourcePath, Format: sourceFormat}, targetPath)
}

type diskImportOrigin struct {
	Path, Format, Revision string
	VirtualBytes           uint64
	Export                 VMImportExport     `json:",omitzero"`
	OVFModel               VMNICModel         `json:",omitempty"`
	OVFAdapters            OVFNetworkAdapters `json:",omitempty"`
}

type openDiskImport struct {
	snapshotProgress   func(SnapshotRestoreProgress)
	file               *os.File
	info               unix.Stat_t
	format, driver     string
	argument, extent   string
	size               int64
	managedSnapshots   bool
	sandbox            diskToolSandbox
	checkBeforePublish func() error
	prepareOutput      func(*os.File) error
}

func convertDisk(ctx context.Context, origin diskImportOrigin, targetPath string) (DiskConversion, error) {
	sourcePath, sourceFormat := origin.Path, origin.Format
	driver, err := diskImportDriver(sourceFormat)
	if err != nil {
		return DiskConversion{}, err
	}
	if !filepath.IsAbs(sourcePath) {
		return DiskConversion{}, errors.New("use an absolute source disk path")
	}

	source, before, err := openImportDisk(sourcePath)
	if err != nil {
		return DiskConversion{}, err
	}
	defer source.Close()
	if origin.Revision != "" {
		if importDiskRevision(before) != origin.Revision {
			return DiskConversion{}, ErrImportChanged
		}
		if before.Uid != 0 || before.Mode&0022 != 0 {
			return DiskConversion{}, ErrImportSource
		}
	}
	input := openDiskImport{file: source, info: before, format: sourceFormat, driver: driver,
		argument: importSource, extent: importSource, size: before.Size}
	return convertOpenDisk(ctx, input, origin.VirtualBytes, targetPath)
}

func convertOpenDisk(ctx context.Context, source openDiskImport, capacity uint64, targetPath string) (DiskConversion, error) {
	root, name, err := openDiskConversionTarget(targetPath)
	if err != nil {
		return DiskConversion{}, err
	}
	defer root.Close()
	return convertOpenDiskAt(ctx, source, capacity, root, name)
}

func openDiskConversionTarget(targetPath string) (*os.Root, string, error) {
	if !filepath.IsAbs(targetPath) || filepath.Ext(targetPath) != ".qcow2" {
		return nil, "", errors.New("use an absolute .qcow2 destination path")
	}
	directory, name := filepath.Split(targetPath)
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, "", err
	}
	if _, err := root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		root.Close()
		if err == nil {
			err = os.ErrExist
		}
		return nil, "", fmt.Errorf("destination disk: %w", err)
	}
	return root, name, nil
}

func convertOpenDiskAt(ctx context.Context, source openDiskImport, capacity uint64, root *os.Root, name string) (DiskConversion, error) {
	files := []*os.File{source.file}
	input, err := source.sandbox.inspectDisk(ctx, files, source.driver, source.argument, source.extent, source.managedSnapshots)
	if err != nil {
		if ctx.Err() != nil {
			return DiskConversion{}, ctx.Err()
		}
		return DiskConversion{}, fmt.Errorf("%w: %w", ErrImportFormat, err)
	}
	if source.driver == "raw" && input.VirtualSize != uint64(source.size) {
		return DiskConversion{}, ErrImportFormat
	}
	if capacity != 0 && capacity != input.VirtualSize {
		return DiskConversion{}, ErrImportChanged
	}
	measured, err := source.sandbox.image(ctx, files, "measure", "--output=json", "-f", source.driver, "-O", "qcow2", source.argument)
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
	var owner unix.Stat_t
	credential := source.sandbox.credential
	if credential != nil {
		if err := unix.Fstat(tempFD, &owner); err != nil {
			return DiskConversion{}, err
		}
		if err := temp.Chown(int(credential.Uid), -1); err != nil {
			return DiskConversion{}, err
		}
	}
	files = append(files, temp)
	if err := source.runImageOperation(ctx, files, "copy", "convert", "-f", source.driver, "-O", "qcow2", source.argument, importTarget); err != nil {
		return DiskConversion{}, err
	}
	outputSandbox := diskToolSandbox{credential: credential}
	output, err := outputSandbox.inspectDisk(ctx, files, "qcow2", importTarget, importTarget, false)
	if err != nil {
		return DiskConversion{}, err
	}
	if output.VirtualSize != input.VirtualSize {
		return DiskConversion{}, errors.New("converted disk capacity does not match the source")
	}
	if err := source.runImageOperation(ctx, files, "verify", "compare", "-f", source.driver, "-F", "qcow2", source.argument, importTarget); err != nil {
		return DiskConversion{}, err
	}
	if credential != nil {
		if err := temp.Chown(int(owner.Uid), -1); err != nil {
			return DiskConversion{}, err
		}
	}
	var after unix.Stat_t
	if err := unix.Fstat(int(source.file.Fd()), &after); err != nil {
		return DiskConversion{}, err
	}
	if importDiskRevision(after) != importDiskRevision(source.info) {
		return DiskConversion{}, ErrImportChanged
	}
	if source.prepareOutput != nil {
		if err := source.prepareOutput(temp); err != nil {
			return DiskConversion{}, err
		}
	}
	if err := temp.Sync(); err != nil {
		return DiskConversion{}, err
	}
	if source.checkBeforePublish != nil {
		if err := source.checkBeforePublish(); err != nil {
			return DiskConversion{}, err
		}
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
	return DiskConversion{SourceFormat: source.format, Format: "qcow2", VirtualBytes: output.VirtualSize}, nil
}

func openImportDisk(path string) (*os.File, unix.Stat_t, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, unix.Stat_t{}, fmt.Errorf("%w: %w", ErrImportSource, err)
	}
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil || info.Mode&unix.S_IFMT != unix.S_IFREG || info.Size <= 0 {
		unix.Close(fd)
		return nil, unix.Stat_t{}, ErrImportSource
	}
	return os.NewFile(uintptr(fd), path), info, nil
}

func importDiskRevision(info unix.Stat_t) string {
	identity := fmt.Sprintf("%d:%d:%d:%d:%d:%d:%d", info.Dev, info.Ino, info.Size, info.Mtim.Sec, info.Mtim.Nsec, info.Ctim.Sec, info.Ctim.Nsec)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(identity)))
}

func inspectImportDisk(ctx context.Context, files []*os.File, driver, source, extent string) (diskImage, error) {
	return inspectConversionDisk(ctx, files, driver, source, extent, false)
}

func inspectConversionDisk(ctx context.Context, files []*os.File, driver, source, extent string, managedSnapshots bool) (diskImage, error) {
	return (diskToolSandbox{}).inspectDisk(ctx, files, driver, source, extent, managedSnapshots)
}

func (sandbox diskToolSandbox) inspectDisk(ctx context.Context, files []*os.File, driver, source, extent string, managedSnapshots bool) (diskImage, error) {
	data, err := sandbox.image(ctx, files, "info", "--output=json", "-f", driver, source)
	if err != nil {
		return diskImage{}, err
	}
	var image diskImage
	if err := json.Unmarshal(data, &image); err != nil {
		return diskImage{}, fmt.Errorf("read source disk metadata: %w", err)
	}
	details := image.FormatSpecific.Data
	if image.Format != driver || image.VirtualSize == 0 || image.VirtualSize > math.MaxInt64 ||
		image.BackingFilename != sandbox.expectedBacking || image.Encrypted || details.DataFile != "" || details.Corrupt {
		return diskImage{}, errors.New("disk must be standalone, unencrypted, and free of snapshot dependencies")
	}
	if sandbox.expectedBacking != "" {
		var metadata struct {
			Format string `json:"backing-filename-format"`
		}
		if driver != "qcow2" || json.Unmarshal(data, &metadata) != nil || metadata.Format != "qcow2" {
			return diskImage{}, ErrImportFormat
		}
	}
	if len(image.Snapshots) != 0 && (!managedSnapshots || driver != "qcow2") {
		return diskImage{}, errors.New("only a managed QCOW2 system disk may contain internal snapshots during conversion")
	}
	if driver == "vmdk" && (len(details.Extents) != 1 || !sameDiskImportExtent(details.Extents[0].Filename, extent)) {
		return diskImage{}, errors.New("VMDK must contain a single extent in the source file")
	}
	return image, nil
}

type diskImportExtent struct {
	Driver string `json:"driver"`
	Offset int64  `json:"offset"`
	Size   int64  `json:"size"`
	File   struct {
		Driver   string `json:"driver"`
		Filename string `json:"filename"`
	} `json:"file"`
}

func sameDiskImportExtent(actual, expected string) bool {
	if actual == expected {
		return true
	}
	var extents [2]diskImportExtent
	for index, value := range []string{actual, expected} {
		options, ok := strings.CutPrefix(value, "json:")
		if !ok {
			return false
		}
		decoder := json.NewDecoder(strings.NewReader(options))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&extents[index]) != nil || decoder.Decode(new(any)) != io.EOF {
			return false
		}
	}
	return extents[0] == extents[1]
}

func runDiskImport(ctx context.Context, files []*os.File, arguments ...string) ([]byte, error) {
	return (diskToolSandbox{}).image(ctx, files, arguments...)
}

func diskOwnerCredential(disk openDiskImport) *syscall.Credential {
	if disk.info.Uid == 0 && disk.info.Gid == 0 {
		return nil
	}
	return &syscall.Credential{Uid: disk.info.Uid, Gid: disk.info.Gid}
}

const diskToolSocketDirectory = "/run/bbh-disk-tool"

type diskToolSandbox struct {
	expectedBacking  string
	chain            []*os.File
	socketDirectory  string
	writeSocket      bool
	credential       *syscall.Credential
	socketActivation bool
}

func (sandbox diskToolSandbox) command(ctx context.Context, files []*os.File, tool string, arguments ...string) *exec.Cmd {
	args := []string{
		"--unshare-user", "--disable-userns", "--unshare-pid", "--unshare-net", "--unshare-ipc", "--unshare-uts",
		"--die-with-parent", "--new-session", "--cap-drop", "ALL",
		"--clearenv", "--setenv", "LC_ALL", "C", "--chdir", "/",
		"--ro-bind", tool, tool,
		"--ro-bind", "/usr/lib/x86_64-linux-gnu", "/usr/lib/x86_64-linux-gnu",
		"--ro-bind", "/usr/lib64", "/usr/lib64",
		"--symlink", "usr/lib", "/lib", "--symlink", "usr/lib64", "/lib64",
		"--proc", "/proc", "--dev", "/dev",
	}
	// Only the explicitly opened read-only layers are visible. Never mount
	// the source directory or derive a host pathname from image metadata.
	if len(sandbox.chain) > 0 {
		args = append(args, "--dir", "/chain")
		files = append([]*os.File(nil), files...)
		for _, layer := range sandbox.chain {
			args = append(args, "--symlink", "/proc/self/fd/"+strconv.Itoa(3+len(files)), "/chain/"+filepath.Base(layer.Name()))
			files = append(files, layer)
		}
	}
	if sandbox.socketDirectory != "" {
		bind := "--ro-bind"
		if sandbox.writeSocket {
			bind = "--bind"
		}
		args = append(args, bind, sandbox.socketDirectory, diskToolSocketDirectory)
	}
	if sandbox.socketActivation {
		args = append(args, "--as-pid-1", "--setenv", "LISTEN_PID", "1", "--setenv", "LISTEN_FDS", "1")
	}
	args = append(args, "--remount-ro", "/", "--", tool)
	command := exec.CommandContext(ctx, diskConverter, append(args, arguments...)...)
	command.ExtraFiles = files
	if sandbox.credential != nil {
		command.SysProcAttr = &syscall.SysProcAttr{Credential: sandbox.credential}
	}
	return command
}

func (sandbox diskToolSandbox) image(ctx context.Context, files []*os.File, arguments ...string) ([]byte, error) {
	command := sandbox.command(ctx, files, imageTool, arguments...)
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
