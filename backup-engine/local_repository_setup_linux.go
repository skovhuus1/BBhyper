package backup

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
	"virtualization-platform/storage-engine"
)

type localBackupStorage struct {
	LocalBackupStorage
	path        string
	fingerprint string
	mountID     string
	inspectOnly bool
}

func LocalBackupStorageChoices(ctx context.Context) ([]LocalBackupStorage, error) {
	storage, err := localBackupStorageChoices(ctx)
	if err != nil {
		return nil, err
	}
	choices := make([]LocalBackupStorage, 0, len(storage))
	for _, item := range storage {
		choices = append(choices, item.LocalBackupStorage)
	}
	return choices, nil
}

func localBackupStorageChoices(ctx context.Context) ([]localBackupStorage, error) {
	return scanLocalBackupStorage(ctx, false)
}

func scanLocalBackupStorage(ctx context.Context, inspectOnly bool) ([]localBackupStorage, error) {
	result := []localBackupStorage{}
	if local, err := readLocalBackupStorage(localBackupRoot, "BBHyper", inspectOnly); err == nil {
		result = append(result, local)
	}
	file, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return addLocalBackupVolumes(ctx, file, localBackupVolumes, result, inspectOnly)
}

func addLocalBackupVolumes(ctx context.Context, mounts io.Reader, volumes string, result []localBackupStorage, inspectOnly bool) ([]localBackupStorage, error) {
	reader := bufio.NewScanner(mounts)
	reader.Buffer(make([]byte, 4096), 128<<10)
	seen := make(map[string]bool)
	for reader.Scan() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		before, after, ok := strings.Cut(reader.Text(), " - ")
		parts := strings.Fields(before)
		filesystem := strings.Fields(after)
		if !ok || len(parts) < 6 || len(filesystem) < 2 {
			continue
		}
		location := mountInfoEscapes.Replace(parts[4])
		if filepath.Dir(location) != volumes || seen[location] {
			continue
		}
		if entry, err := readLocalBackupStorage(location, filepath.Base(location), inspectOnly); err == nil {
			// A covered mount may precede the live mount at the same path.
			if parts[0] != entry.mountID {
				continue
			}
			seen[location] = true
			entry.ExternalDrive = mountedUSBFilesystem(parts[3], filesystem[0], mountInfoEscapes.Replace(filesystem[1]))
			result = append(result, entry)
		}
	}
	return result, reader.Err()
}

func readLocalBackupStorage(location, name string, inspectOnly bool) (localBackupStorage, error) {
	file, err := openLocalStorageDirectory(location)
	if err != nil {
		return localBackupStorage{}, err
	}
	defer file.Close()
	identity, stat, err := localFilesystem(file, inspectOnly)
	if err != nil {
		return localBackupStorage{}, err
	}
	choice := LocalBackupStorage{
		ID: storage.LocalMountedStorageID(location, identity), Name: name,
		CapacityBytes: stat.Blocks * uint64(stat.Bsize), FreeBytes: stat.Bavail * uint64(stat.Bsize),
	}
	if !choice.Valid() {
		return localBackupStorage{}, ErrLocalBackupStorage
	}
	return localBackupStorage{LocalBackupStorage: choice, path: location, fingerprint: identity,
		mountID: backupDirectoryMountID(file), inspectOnly: inspectOnly}, nil
}

func openLocalStorageDirectory(location string) (*os.File, error) {
	fd, err := unix.Open(location, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), location), nil
}

func localFilesystem(directory *os.File, allowReadOnly bool) (string, unix.Statfs_t, error) {
	var stat unix.Statfs_t
	if err := unix.Fstatfs(int(directory.Fd()), &stat); err != nil {
		return "", stat, err
	}
	switch stat.Type {
	case unix.EXT4_SUPER_MAGIC, unix.XFS_SUPER_MAGIC, unix.BTRFS_SUPER_MAGIC:
	default:
		return "", stat, ErrLocalBackupStorage
	}
	if stat.Bsize <= 0 || (!allowReadOnly && stat.Flags&unix.ST_RDONLY != 0) {
		return "", stat, ErrLocalBackupStorage
	}
	return storage.LocalFilesystemFingerprint(stat), stat, nil
}

func pickLocalBackupStorage(ctx context.Context, request LocalRepositoryRequest) (localBackupStorage, error) {
	if !request.Valid() {
		return localBackupStorage{}, ErrLocalBackupStorage
	}
	choice, err := findLocalBackupStorage(ctx, request.StorageID, request.ExternalDrive)
	if err != nil {
		return localBackupStorage{}, err
	}
	if request.MaximumBytes > choice.CapacityBytes {
		return localBackupStorage{}, ErrRepositoryCapacity
	}
	return choice, nil
}

func findLocalBackupStorage(ctx context.Context, id string, external bool) (localBackupStorage, error) {
	return lookupLocalBackupStorage(ctx, id, external, false)
}

func lookupLocalBackupStorage(ctx context.Context, id string, external, inspectOnly bool) (localBackupStorage, error) {
	if !ValidID(id) {
		return localBackupStorage{}, ErrLocalBackupStorage
	}
	choices, err := scanLocalBackupStorage(ctx, inspectOnly)
	if err != nil {
		return localBackupStorage{}, err
	}
	for _, choice := range choices {
		if choice.ID == id && (!external || choice.ExternalDrive) {
			return choice, nil
		}
	}
	return localBackupStorage{}, ErrLocalBackupStorage
}

func (storage localBackupStorage) open() (*os.File, error) {
	directory, err := openLocalStorageDirectory(storage.path)
	if err != nil {
		return nil, err
	}
	fingerprint, _, err := localFilesystem(directory, storage.inspectOnly)
	if err != nil || fingerprint != storage.fingerprint ||
		(storage.ExternalDrive && (backupDirectoryMountID(directory) != storage.mountID || !verifiedExternalBackupMount(storage.path, directory))) {
		directory.Close()
		return nil, errors.Join(ErrLocalBackupStorage, err)
	}
	return directory, nil
}

func openLocalRepositoryDirectory(parent *os.File, directory string, create bool) (*os.File, error) {
	current := parent
	for component := range strings.SplitSeq(directory, "/") {
		if create {
			err := unix.Mkdirat(int(current.Fd()), component, 0700)
			if err == nil {
				err = current.Sync()
			}
			if err != nil && !errors.Is(err, os.ErrExist) {
				if current != parent {
					current.Close()
				}
				return nil, err
			}
		}
		fd, err := unix.Openat2(int(current.Fd()), component, &unix.OpenHow{
			Flags:   unix.O_DIRECTORY | unix.O_RDONLY | unix.O_CLOEXEC,
			Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
		})
		if current != parent {
			current.Close()
		}
		if err != nil {
			return nil, err
		}
		current = os.NewFile(uintptr(fd), component)
	}
	return current, nil
}

func TestLocalRepository(ctx context.Context, request LocalRepositoryRequest) (LocalRepositoryCheck, error) {
	storage, err := pickLocalBackupStorage(ctx, request)
	if err != nil {
		return LocalRepositoryCheck{}, err
	}
	return testLocalRepository(storage, request)
}

func testLocalRepository(storage localBackupStorage, request LocalRepositoryRequest) (LocalRepositoryCheck, error) {
	root, err := storage.open()
	if err != nil {
		return LocalRepositoryCheck{}, err
	}
	defer root.Close()
	target, err := openLocalRepositoryDirectory(root, request.Directory, false)
	if err == nil {
		defer target.Close()
		repository, err := inspectLocalRepositoryTarget(storage, request, target)
		if err != nil {
			return LocalRepositoryCheck{}, err
		}
		repository.Close()
	} else if !errors.Is(err, os.ErrNotExist) {
		return LocalRepositoryCheck{}, errors.Join(ErrLocalBackupStorage, err)
	}
	return probeLocalBackupStorage(root, request.MaximumBytes)
}

func probeLocalBackupStorage(directory *os.File, maximum uint64) (LocalRepositoryCheck, error) {
	root, err := os.OpenRoot(fmt.Sprintf("/proc/self/fd/%d", directory.Fd()))
	if err != nil {
		return LocalRepositoryCheck{}, err
	}
	defer root.Close()
	var nonce [16]byte
	rand.Read(nonce[:])
	name := fmt.Sprintf(".bbhyper-backup-probe-%x", nonce)
	if err := publishMetadata(directory, name, nonce[:]); err != nil {
		if !errors.Is(err, os.ErrExist) {
			_ = root.Remove(name)
		}
		return LocalRepositoryCheck{}, err
	}
	read, readErr := readMetadata(root, name, int64(len(nonce)))
	removeErr := root.Remove(name)
	if err := errors.Join(readErr, removeErr, directory.Sync()); err != nil || string(read) != string(nonce[:]) {
		return LocalRepositoryCheck{}, errors.Join(ErrLocalBackupStorage, err)
	}
	_, stat, err := localFilesystem(directory, false)
	if err != nil {
		return LocalRepositoryCheck{}, err
	}
	available := stat.Bavail * uint64(stat.Bsize)
	if maximum != 0 {
		available = min(available, maximum)
	}
	return LocalRepositoryCheck{Ready: true, ProbeCleaned: true, AvailableBytes: available}, nil
}

func RegisterLocalRepository(ctx context.Context, request LocalRepositoryRegistration) (LocalRepositoryCheck, error) {
	if !request.Valid() {
		return LocalRepositoryCheck{}, ErrRepository
	}
	storage, err := pickLocalBackupStorage(ctx, request.LocalRepositoryRequest)
	if err != nil {
		return LocalRepositoryCheck{}, err
	}
	return registerLocalRepository(ctx, storage, request, ManagedRepositoriesDir)
}

func registerLocalRepository(ctx context.Context, storage localBackupStorage, request LocalRepositoryRegistration, config string) (LocalRepositoryCheck, error) {
	check, err := testLocalRepository(storage, request.LocalRepositoryRequest)
	if err != nil {
		return LocalRepositoryCheck{}, err
	}
	root, err := storage.open()
	if err != nil {
		return LocalRepositoryCheck{}, err
	}
	defer root.Close()
	target, err := openLocalRepositoryDirectory(root, request.Directory, true)
	if err != nil {
		return LocalRepositoryCheck{}, err
	}
	defer target.Close()
	repository, err := inspectLocalRepositoryTarget(storage, request.LocalRepositoryRequest, target)
	if err != nil {
		return LocalRepositoryCheck{}, err
	}
	defer repository.Close()
	if err := initializeRepository(repository); err != nil {
		return LocalRepositoryCheck{}, err
	}
	description := ManagedRepository{ID: request.RepositoryID, Name: request.Name, Path: filepath.Join(storage.path, request.Directory),
		StorageFingerprint: storage.fingerprint, ExternalDrive: request.ExternalDrive}
	err = publishLocalRepository(config, description, repository, func() error {
		if request.MaximumBytes != 0 {
			return repository.configureCapacity(ctx, request.MaximumBytes)
		}
		limit, err := repository.capacityLimit()
		if err == nil && limit != 0 {
			return ErrManagedRepository
		}
		return err
	})
	if err != nil {
		return LocalRepositoryCheck{}, err
	}
	return check, nil
}

func inspectLocalRepositoryTarget(storage localBackupStorage, request LocalRepositoryRequest, target *os.File) (_ *Repository, err error) {
	repository, err := openDirectory(filepath.Join(storage.path, request.Directory))
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			repository.Close()
		}
	}()
	first, err := target.Stat()
	if err != nil {
		return nil, err
	}
	second, err := repository.dir.Stat()
	if err != nil || !os.SameFile(first, second) {
		return nil, errors.Join(ErrLocalBackupStorage, err)
	}
	marker, err := readMetadata(repository.root, managedIdentity, 128)
	if err == nil {
		if string(marker) != request.RepositoryID {
			return nil, ErrManagedRepository
		}
		return repository, repository.checkFormat()
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	entries, err := repository.root.Open(".")
	if err != nil {
		return nil, err
	}
	defer entries.Close()
	items, err := entries.Readdirnames(2)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(items) == 1 && items[0] == repositoryName {
		return repository, repository.checkFormat()
	}
	if len(items) != 0 {
		return nil, ErrRepository
	}
	return repository, nil
}
