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
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
)

const (
	guestfish                 = "/usr/bin/guestfish"
	guestRecoveryCache        = "/var/cache/" + GuestRecoveryCacheDirectory
	maxGuestListing           = 16 << 20
	guestRecoveryBootTimeout  = 75 * time.Second
	guestRecoveryReady        = "BBHYPER_GUESTFS_READY"
	guestRecoverySoftwareBoot = "software-boot-id"
)

var errGuestRecoveryBootTimeout = errors.New("guest filesystem appliance startup timed out")

type guestRecoveryReader func([]string, func(io.Reader) error) error

func backupGuestReader(ctx context.Context, point *backup.Point, diskID string) guestRecoveryReader {
	return func(operations []string, consume func(io.Reader) error) error {
		return readGuestBackup(ctx, point, diskID, operations, consume)
	}
}

func ListBackupFilesystems(ctx context.Context, point *backup.Point) ([]BackupFilesystem, error) {
	return ListBackupDiskFilesystems(ctx, point, "")
}

func ListBackupDiskFilesystems(ctx context.Context, point *backup.Point, diskID string) ([]BackupFilesystem, error) {
	return backupGuestReader(ctx, point, diskID).filesystems()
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
	return backupGuestReader(ctx, point, "").directory(device, directory)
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
	return backupGuestReader(ctx, point, "").recoverFile(ctx, device, guestPath, target)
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
			return ErrRecoveryNotRegularFile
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

func readGuestBackup(ctx context.Context, point *backup.Point, diskID string, operations []string, consume func(io.Reader) error) error {
	if _, err := os.Stat(guestfish); err != nil {
		return fmt.Errorf("guest filesystem recovery requires guestfish: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	return withVerifiedBackupDiskView(ctx, point, diskID, func(view *backupDiskView) error {
		return runGuestRecovery(ctx, view.work, operations, consume)
	})
}

func withVerifiedBackupDiskView(ctx context.Context, point *backup.Point, diskID string, use func(*backupDiskView) error) error {
	entry, capacity, err := point.Manifest.DiskFile(diskID)
	if err != nil {
		return err
	}
	format := "qcow2"
	var file *os.File
	_, indexed := point.Manifest.IndexedDiskCapacity(entry.Name)
	if indexed {
		format = "raw"
		file, err = point.MaterializeDiskIndex(ctx, entry.Name, os.TempDir())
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
	if image.VirtualSize != capacity {
		return backup.ErrIntegrity
	}
	// Chunk reconstruction returns an unnamed file. Expose both formats
	// through a read-only socket using the inherited disk descriptor.
	view, err := openReadOnlyDiskView(ctx, openDiskImport{file: file, info: before}, format, "")
	if err != nil {
		return err
	}
	err = use(view)
	view.Close()
	if err != nil {
		return err
	}
	if !indexed {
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

func openGuestRecoveryCache() (_ *os.File, err error) {
	if err := os.MkdirAll(guestRecoveryCache, 0700); err != nil {
		return nil, err
	}
	cacheFD, err := unix.Open(guestRecoveryCache, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	cache := os.NewFile(uintptr(cacheFD), "libguestfs appliance cache")
	defer func() {
		if err != nil {
			_ = cache.Close()
		}
	}()
	var info unix.Stat_t
	if err := unix.Fstat(cacheFD, &info); err != nil {
		return nil, err
	}
	if info.Uid != 0 || info.Mode&0077 != 0 {
		return nil, errors.New("libguestfs appliance cache must be private and root-owned")
	}
	return cache, nil
}

func runGuestRecovery(ctx context.Context, socketDirectory string, operations []string, consume func(io.Reader) error) error {
	cache, err := openGuestRecoveryCache()
	if err != nil {
		return err
	}
	defer cache.Close()

	device, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err != nil {
		return runGuestRecoveryBackend(ctx, cache, socketDirectory, operations, consume, true)
	}
	_ = device.Close()

	// Each request can start a separate worker. Give acceleration another chance on reboot.
	bootID, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if len(bootID) != 0 && guestRecoveryPrefersSoftware(cache, bootID) {
		return runGuestRecoveryBackend(ctx, cache, socketDirectory, operations, consume, true)
	}
	err = runGuestRecoveryBackend(ctx, cache, socketDirectory, operations, consume, false)
	if !errors.Is(err, errGuestRecoveryBootTimeout) || ctx.Err() != nil {
		return err
	}

	err = runGuestRecoveryBackend(ctx, cache, socketDirectory, operations, consume, true)
	if err == nil && len(bootID) != 0 {
		rememberGuestRecoverySoftware(cache, bootID)
	}
	return err
}

func guestRecoveryPrefersSoftware(cache *os.File, bootID []byte) bool {
	fd, err := unix.Openat(int(cache.Fd()), guestRecoverySoftwareBoot, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	defer unix.Close(fd)
	var marker [64]byte
	size, err := unix.Read(fd, marker[:])
	return err == nil && bytes.Equal(marker[:size], bootID)
}

func rememberGuestRecoverySoftware(cache *os.File, bootID []byte) {
	fd, err := unix.Openat(int(cache.Fd()), guestRecoverySoftwareBoot,
		unix.O_WRONLY|unix.O_CREAT|unix.O_TRUNC|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0600)
	if err != nil {
		return
	}
	defer unix.Close(fd)
	_, _ = unix.Write(fd, bootID)
}

func runGuestRecoveryBackend(ctx context.Context, cache *os.File, socketDirectory string, operations []string,
	consume func(io.Reader) error, software bool,
) error {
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
		"--ro-bind", socketDirectory, diskToolSocketDirectory,
	}
	bootTimeout := guestRecoveryBootTimeout
	if software {
		args = append(args, "--setenv", "LIBGUESTFS_BACKEND_SETTINGS", "force_tcg")
		bootTimeout = 0
	}
	args = append(args, "--remount-ro", "/", "--", "/usr/bin/stdbuf", "-oL", guestfish, "--ro", "--format=raw",
		"-a", "nbd://?socket="+diskToolSocketDirectory+"/"+backupViewSocket, "--", "run", ":",
		"echo", guestRecoveryReady, ":")
	return runGuestRecoveryCommand(ctx, diskConverter, append(args, operations...), []*os.File{cache}, bootTimeout, consume)
}

func runGuestRecoveryCommand(ctx context.Context, executable string, args []string, files []*os.File,
	bootTimeout time.Duration, consume func(io.Reader) error,
) error {
	processContext, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	command := exec.CommandContext(processContext, executable, args...)
	command.ExtraFiles = files
	command.WaitDelay = 5 * time.Second
	var diagnostics bytes.Buffer
	command.Stderr = &diagnostics
	stdout, err := command.StdoutPipe()
	if err != nil {
		return err
	}
	if err := command.Start(); err != nil {
		return err
	}
	stopClose := context.AfterFunc(processContext, func() { _ = stdout.Close() })
	defer stopClose()

	// A stalled appliance is safe to retry before forwarding any operation output.
	var timer *time.Timer
	if bootTimeout > 0 {
		timer = time.AfterFunc(bootTimeout, func() { cancel(errGuestRecoveryBootTimeout) })
	}
	reader := bufio.NewReader(stdout)
	ready, readErr := reader.ReadSlice('\n')
	if timer != nil && !timer.Stop() {
		cancel(errGuestRecoveryBootTimeout)
	}
	if cause := context.Cause(processContext); cause != nil {
		_ = command.Wait()
		return cause
	}
	if readErr == nil {
		if string(ready) == guestRecoveryReady+"\n" {
			readErr = consume(reader)
		} else {
			readErr = errors.New("guest filesystem appliance did not report readiness")
		}
	}
	if readErr != nil {
		cancel(nil)
	}
	processErr := command.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	if processErr != nil && diagnostics.Len() != 0 {
		return errors.Join(readErr, fmt.Errorf("read guest filesystem: %w: %s", processErr, strings.TrimSpace(diagnostics.String())))
	}
	if readErr != nil {
		return readErr
	}
	return processErr
}
