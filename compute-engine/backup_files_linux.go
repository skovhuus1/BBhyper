package compute

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
)

const (
	guestfish          = "/usr/bin/guestfish"
	guestRecoveryCache = "/var/cache/bbhyper/guestfs"
	maxGuestListing    = 16 << 20
)

type BackupFilesystem struct {
	Device string `json:"device"`
	Type   string `json:"type"`
}

type BackupDirectoryEntry struct {
	Name       string `json:"name"`
	NameBase64 string `json:"nameBase64,omitempty"`
}

type RecoveredFile struct {
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type guestRecoveryReader func([]string, func(io.Reader) error) error

func backupGuestReader(ctx context.Context, point *backup.Point) guestRecoveryReader {
	return func(operations []string, consume func(io.Reader) error) error {
		return readGuestBackup(ctx, point, operations, consume)
	}
}

func ListBackupFilesystems(ctx context.Context, point *backup.Point) ([]BackupFilesystem, error) {
	return backupGuestReader(ctx, point).filesystems()
}

func (read guestRecoveryReader) filesystems() ([]BackupFilesystem, error) {
	var raw []byte
	err := read([]string{"list-filesystems"}, readGuestListing(&raw))
	if err != nil {
		return nil, err
	}
	list := make([]BackupFilesystem, 0)
	for line := range strings.SplitSeq(strings.TrimRight(string(raw), "\n"), "\n") {
		if line == "" {
			continue
		}
		cut := strings.LastIndex(line, ": ")
		if cut < 0 {
			return nil, errors.New("invalid guest filesystem listing")
		}
		device, kind := line[:cut], line[cut+2:]
		if validGuestDevice(device) && kind != "unknown" && kind != "swap" {
			list = append(list, BackupFilesystem{Device: device, Type: kind})
		}
	}
	slices.SortFunc(list, func(a, b BackupFilesystem) int { return strings.Compare(a.Device, b.Device) })
	return list, nil
}

func ListBackupDirectory(ctx context.Context, point *backup.Point, device, directory string) ([]BackupDirectoryEntry, error) {
	return backupGuestReader(ctx, point).directory(device, directory)
}

func (read guestRecoveryReader) directory(device, directory string) ([]BackupDirectoryEntry, error) {
	if !validGuestDevice(device) || !validGuestPath(directory) {
		return nil, errors.New("provide a guest filesystem device and an absolute guest directory")
	}
	var raw []byte
	args := []string{"mount-ro", device, "/", ":", "ls0", directory, "-"}
	if err := read(args, readGuestListing(&raw)); err != nil {
		return nil, err
	}
	list := make([]BackupDirectoryEntry, 0)
	if len(raw) == 0 {
		return list, nil
	}
	if raw[len(raw)-1] != 0 {
		return nil, errors.New("invalid guest directory listing")
	}
	names := bytes.Split(raw[:len(raw)-1], []byte{0})
	slices.SortFunc(names, bytes.Compare)
	for _, name := range names {
		entry := BackupDirectoryEntry{Name: strings.ToValidUTF8(string(name), "\uFFFD")}
		if !utf8.Valid(name) {
			entry.NameBase64 = base64.StdEncoding.EncodeToString(name)
		}
		list = append(list, entry)
	}
	return list, nil
}

func RestoreLocalBackupFile(ctx context.Context, point *backup.Point, device, guestPath, target string) (RecoveredFile, error) {
	return backupGuestReader(ctx, point).recoverFile(ctx, device, guestPath, target)
}

func (read guestRecoveryReader) recoverFile(ctx context.Context, device, guestPath, target string) (RecoveredFile, error) {
	if !validGuestDevice(device) || !validGuestPath(guestPath) || guestPath == "/" || !filepath.IsAbs(target) {
		return RecoveredFile{}, errors.New("provide a guest filesystem device and absolute guest and destination file paths")
	}
	root, err := os.OpenRoot(filepath.Dir(target))
	if err != nil {
		return RecoveredFile{}, err
	}
	defer root.Close()
	name := filepath.Base(target)
	if _, err := root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = os.ErrExist
		}
		return RecoveredFile{}, fmt.Errorf("destination file: %w", err)
	}
	dir, err := root.Open(".")
	if err != nil {
		return RecoveredFile{}, err
	}
	defer dir.Close()
	output, err := newUnpublishedFile(dir, "recovered file")
	if err != nil {
		return RecoveredFile{}, err
	}
	defer output.Close()
	digest := sha256.New()
	var count int64
	args := []string{"mount-ro", device, "/", ":", "is-file", guestPath, "followsymlinks:false", ":", "download", guestPath, "-"}
	err = read(args, func(stream io.Reader) error {
		reader := bufio.NewReader(stream)
		marker, err := reader.ReadSlice('\n')
		if err != nil || string(marker) != "true\n" {
			return errors.New("the selected guest path does not identify a regular file")
		}
		count, err = backup.Copy(ctx, io.MultiWriter(output, digest), reader)
		return err
	})
	if err != nil {
		return RecoveredFile{}, err
	}
	if err := output.Sync(); err != nil {
		return RecoveredFile{}, err
	}
	if err := ctx.Err(); err != nil {
		return RecoveredFile{}, err
	}
	source := fmt.Sprintf("/proc/self/fd/%d", output.Fd())
	if err := unix.Linkat(unix.AT_FDCWD, source, int(dir.Fd()), name, unix.AT_SYMLINK_FOLLOW); err != nil {
		return RecoveredFile{}, err
	}
	if err := dir.Sync(); err != nil {
		return RecoveredFile{}, err
	}
	return RecoveredFile{Bytes: count, SHA256: fmt.Sprintf("%x", digest.Sum(nil))}, nil
}

func validGuestPath(p string) bool {
	return path.IsAbs(p) && path.Clean(p) == p && len(p) < 4096 && !strings.ContainsRune(p, 0)
}

func validGuestDevice(device string) bool {
	device = strings.TrimPrefix(device, "btrfsvol:")
	return strings.HasPrefix(device, "/dev/") && validGuestPath(device) && !strings.ContainsAny(device, "\r\n")
}

func readGuestListing(raw *[]byte) func(io.Reader) error {
	return func(stream io.Reader) error {
		data, err := io.ReadAll(io.LimitReader(stream, maxGuestListing+1))
		if err != nil {
			return err
		}
		if len(data) > maxGuestListing {
			return errors.New("guest listing exceeds the supported size")
		}
		*raw = data
		return nil
	}
}

func readGuestBackup(ctx context.Context, point *backup.Point, operations []string, consume func(io.Reader) error) error {
	if _, err := os.Stat(guestfish); err != nil {
		return fmt.Errorf("guest filesystem recovery requires guestfish: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	for _, entry := range point.Manifest.Files {
		if entry.Name != backup.DiskName && entry.Name != backup.DiskIndexName {
			continue
		}
		var file *os.File
		var err error
		format := "qcow2"
		if entry.Name == backup.DiskIndexName {
			format = "raw"
			file, err = point.MaterializeChunkedDisk(ctx, os.TempDir())
		} else {
			file, err = point.OpenVerified(ctx, entry)
		}
		if err != nil {
			return err
		}
		defer file.Close()
		var before unix.Stat_t
		if err := unix.Fstat(int(file.Fd()), &before); err != nil {
			return err
		}
		image, err := inspectImportDisk(ctx, []*os.File{file}, format, importSource, importSource)
		if err != nil {
			return err
		}
		if image.VirtualSize != point.Manifest.VirtualBytes {
			return backup.ErrIntegrity
		}
		if err := runGuestRecovery(ctx, guestRecoveryDisk{file: file, format: format}, operations, consume); err != nil {
			return err
		}
		if entry.Name == backup.DiskName {
			if err := backup.CheckFile(ctx, file, entry); err != nil {
				return err
			}
		}
		var after unix.Stat_t
		if err := unix.Fstat(int(file.Fd()), &after); err != nil {
			return err
		}
		if importDiskRevision(after) != importDiskRevision(before) {
			return backup.ErrIntegrity
		}
		return nil
	}
	return backup.ErrIntegrity
}

type guestRecoveryDisk struct {
	file            *os.File
	format          string
	socketDirectory string
}

func runGuestRecovery(ctx context.Context, disk guestRecoveryDisk, operations []string, consume func(io.Reader) error) error {
	if err := os.MkdirAll(guestRecoveryCache, 0700); err != nil {
		return err
	}
	cacheFD, err := unix.Open(guestRecoveryCache, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	cache := os.NewFile(uintptr(cacheFD), "libguestfs appliance cache")
	defer cache.Close()
	var info unix.Stat_t
	if err := unix.Fstat(cacheFD, &info); err != nil {
		return err
	}
	if info.Uid != 0 || info.Mode&0077 != 0 {
		return errors.New("libguestfs appliance cache must be private and root-owned")
	}
	args := []string{
		"--unshare-user", "--disable-userns", "--unshare-pid", "--unshare-net", "--unshare-ipc", "--unshare-uts",
		"--die-with-parent", "--new-session", "--cap-drop", "ALL",
		"--clearenv", "--setenv", "LC_ALL", "C", "--setenv", "PATH", "/usr/sbin:/usr/bin", "--setenv", "HOME", "/tmp",
		"--setenv", "LIBGUESTFS_BACKEND", "direct", "--setenv", "LIBGUESTFS_CACHEDIR", "/cache", "--chdir", "/",
		"--ro-bind", "/usr", "/usr", "--ro-bind", "/boot", "/boot", "--ro-bind", "/var/lib/dpkg", "/var/lib/dpkg",
		"--ro-bind", "/etc/debian_version", "/etc/debian_version", "--ro-bind-try", "/etc/os-release", "/etc/os-release",
		"--ro-bind-try", "/etc/ld.so.cache", "/etc/ld.so.cache",
		"--symlink", "usr/bin", "/bin", "--symlink", "usr/sbin", "/sbin",
		"--symlink", "usr/lib", "/lib", "--symlink", "usr/lib64", "/lib64",
		"--proc", "/proc", "--dev", "/dev", "--dev-bind-try", "/dev/kvm", "/dev/kvm", "--tmpfs", "/tmp", "--symlink", "../tmp", "/var/tmp",
		"--bind", "/proc/self/fd/3", "/cache",
	}
	files := []*os.File{cache}
	source := "/disk.qcow2"
	if disk.file != nil {
		files = append(files, disk.file)
		args = append(args, "--ro-bind", "/proc/self/fd/4", source)
	} else {
		args = append(args, "--ro-bind", disk.socketDirectory, diskToolSocketDirectory)
		source = "nbd://?socket=" + diskToolSocketDirectory + "/" + backupViewSocket
	}
	args = append(args,
		"--remount-ro", "/", "--", "/usr/bin/stdbuf", "-oL", guestfish, "--ro", "--format="+disk.format, "-a", source,
		"--", "run", ":",
	)
	processContext, cancel := context.WithCancel(ctx)
	defer cancel()
	command := exec.CommandContext(processContext, diskConverter, append(args, operations...)...)
	command.ExtraFiles = files
	var diagnostics bytes.Buffer
	command.Stderr = &diagnostics
	stdout, err := command.StdoutPipe()
	if err != nil {
		return err
	}
	if err := command.Start(); err != nil {
		return err
	}
	readErr := consume(stdout)
	if readErr != nil {
		cancel()
	}
	processErr := command.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	if processErr != nil && diagnostics.Len() != 0 {
		return fmt.Errorf("read guest filesystem: %w: %s", processErr, strings.TrimSpace(diagnostics.String()))
	}
	if readErr != nil {
		return readErr
	}
	return processErr
}
