package storage

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	localISOStoreDirectory = ".bbhyper-iso"
	localISOStoreAttribute = "user.bbhyper.iso-store"
)

func localISOStoreUnit(id string) string {
	return `var-lib-bbhyper-content-iso-.datastores-` + strings.ReplaceAll(id, "-", `\x2d`) + ".mount"
}

// LocalISOStores offers mounted, managed local filesystems. Verification and
// publication of the separate ISO directory happen on first use.
func LocalISOStores() ([]LocalISOStore, error) {
	definitions, err := localDatastoreDefinitions()
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var result []LocalISOStore
	for _, definition := range definitions {
		directory, err := openVerifiedISODataMount(definition)
		if err != nil {
			continue
		}
		var fs unix.Statfs_t
		err = unix.Fstatfs(int(directory.Fd()), &fs)
		directory.Close()
		if err != nil || fs.Frsize <= 0 || fs.Flags&unix.ST_RDONLY != 0 || fs.Bavail > math.MaxUint64/uint64(fs.Frsize) {
			continue
		}
		result = append(result, LocalISOStore{
			ID: definition.Source.UUID, Name: definition.Name, FreeBytes: fs.Bavail * uint64(fs.Frsize),
			Backing: blockBackingForPath(definition.Source.mountDevice()),
		})
	}
	return result, nil
}

// OpenLocalISOStore requires an active bind mount with the selected identity.
// The unmounted alias directory must never become an ISO destination.
func OpenLocalISOStore(id string) (*os.File, error) {
	if !localDatastoreUUID.MatchString(id) {
		return nil, ErrLocalISOStore
	}
	parent, err := unix.Open(filepath.Dir(ManagedISOStorePath(id)), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, errors.Join(ErrLocalISOStore, err)
	}
	defer unix.Close(parent)
	fd, err := unix.Openat(parent, id, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, errors.Join(ErrLocalISOStore, err)
	}
	if !separateISOMount(parent, fd) || !localISODirectoryOwned(fd, id) {
		unix.Close(fd)
		return nil, ErrLocalISOStore
	}
	return os.NewFile(uintptr(fd), ManagedISOStorePath(id)), nil
}

// OpenLocalISOStoreForWrite keeps the datastore registered until the write ends.
func OpenLocalISOStoreForWrite(id string) (*os.File, func(), error) {
	unlock, err := lockLocalISOStore(id, unix.LOCK_SH)
	if err != nil {
		return nil, nil, err
	}
	directory, err := OpenLocalISOStore(id)
	if err != nil {
		unlock()
		return nil, nil, err
	}
	return directory, func() {
		directory.Close()
		unlock()
	}, nil
}

func lockLocalISOStore(id string, mode int) (func(), error) {
	if !localDatastoreUUID.MatchString(id) {
		return nil, ErrLocalISOStore
	}
	directory, err := unix.Open(localDatastoreConfig, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errors.Join(ErrLocalISOStore, err)
	}
	defer unix.Close(directory)
	fd, err := unix.Openat(directory, ".iso-transfer-"+id,
		unix.O_RDWR|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, errors.Join(ErrLocalISOStore, err)
	}
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil || info.Uid != 0 || info.Nlink != 1 ||
		info.Mode&(unix.S_IFMT|0777) != unix.S_IFREG|0600 {
		unix.Close(fd)
		return nil, errors.Join(ErrLocalISOStore, err)
	}
	if err := unix.Flock(fd, mode|unix.LOCK_NB); err != nil {
		unix.Close(fd)
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, ErrLocalDatastoreInUse
		}
		return nil, errors.Join(ErrLocalISOStore, err)
	}
	return func() { unix.Close(fd) }, nil
}

func separateISOMount(parent, directory int) bool {
	var before, after unix.Statx_t
	return unix.Statx(parent, "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID, &before) == nil &&
		unix.Statx(directory, "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID, &after) == nil &&
		before.Mask&unix.STATX_MNT_ID != 0 && after.Mask&unix.STATX_MNT_ID != 0 && before.Mnt_id != after.Mnt_id
}

func localISODirectoryOwned(fd int, id string) bool {
	var stat unix.Stat_t
	if unix.Fstat(fd, &stat) != nil || stat.Uid != 0 || stat.Mode&0777 != 0755 {
		return false
	}
	var label [36]byte
	size, err := unix.Fgetxattr(fd, localISOStoreAttribute, label[:])
	return err == nil && size == len(label) && string(label[:]) == id
}

func EnsureLocalISOStore(ctx context.Context, id string) error {
	if !localDatastoreUUID.MatchString(id) || !LocalDatastoreReady() {
		return ErrLocalISOStore
	}
	if existing, err := OpenLocalISOStore(id); err == nil {
		return existing.Close()
	}
	unlock, err := lockLocalDatastores()
	if err != nil {
		return err
	}
	defer unlock()
	definitions, err := localDatastoreDefinitions()
	if err != nil {
		return errors.Join(ErrLocalISOStore, err)
	}
	for _, definition := range definitions {
		if definition.Source.UUID != id {
			continue
		}
		if !localDatastoreMounted(definition) {
			return ErrLocalISOStore
		}
		if err := prepareLocalISOStore(definition); err != nil {
			return err
		}
		if err := localDatastoreSystemctl(ctx, "start", localISOStoreUnit(id)); err != nil {
			return errors.Join(ErrLocalISOStore, err)
		}
		directory, err := OpenLocalISOStore(id)
		if err != nil {
			return err
		}
		return directory.Close()
	}
	return ErrLocalISOStore
}

func openVerifiedISODataMount(definition localDatastoreDefinition) (*os.File, error) {
	parent, err := unix.Open(localDatastoreRoot, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errors.Join(ErrLocalISOStore, err)
	}
	defer unix.Close(parent)
	fd, err := unix.Openat(parent, definition.Name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errors.Join(ErrLocalISOStore, err)
	}
	var mount, block unix.Stat_t
	if unix.Fstat(fd, &mount) != nil || unix.Stat(definition.Source.mountDevice(), &block) != nil ||
		block.Mode&unix.S_IFMT != unix.S_IFBLK || block.Rdev != mount.Dev || !separateISOMount(parent, fd) {
		unix.Close(fd)
		return nil, ErrLocalISOStore
	}
	return os.NewFile(uintptr(fd), filepath.Join(localDatastoreRoot, definition.Name)), nil
}

func prepareLocalISOStore(definition localDatastoreDefinition) error {
	root, err := openVerifiedISODataMount(definition)
	if err != nil {
		return err
	}
	defer root.Close()
	err = unix.Mkdirat(int(root.Fd()), localISOStoreDirectory, 0755)
	if err != nil && !errors.Is(err, unix.EEXIST) {
		return errors.Join(ErrLocalISOStore, err)
	}
	directory, err := openLocalISOSource(root)
	if err != nil {
		return err
	}
	defer directory.Close()
	fd := int(directory.Fd())
	if localISODirectoryOwned(fd, definition.Source.UUID) {
		return root.Sync()
	}
	var attr [36]byte
	if _, err := unix.Fgetxattr(fd, localISOStoreAttribute, attr[:]); !errors.Is(err, unix.ENODATA) {
		return ErrLocalISOStore
	}
	var stat unix.Stat_t
	if unix.Fstat(fd, &stat) != nil || stat.Uid != 0 || stat.Mode&0022 != 0 {
		return ErrLocalISOStore
	}
	if _, err := directory.Readdirnames(1); !errors.Is(err, io.EOF) {
		return ErrLocalISOStore
	}
	if err := directory.Chmod(0755); err != nil {
		return errors.Join(ErrLocalISOStore, err)
	}
	if err := unix.Fsetxattr(fd, localISOStoreAttribute, []byte(definition.Source.UUID), unix.XATTR_CREATE); err != nil {
		return errors.Join(ErrLocalISOStore, err)
	}
	return errors.Join(directory.Sync(), root.Sync())
}

func openLocalISOSource(root *os.File) (*os.File, error) {
	return openISOChild(root, localISOStoreDirectory)
}

func openISOChild(root *os.File, child string) (*os.File, error) {
	fd, err := unix.Openat2(int(root.Fd()), child, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_XDEV | unix.RESOLVE_NO_SYMLINKS,
	})
	if err != nil {
		return nil, errors.Join(ErrLocalISOStore, err)
	}
	return os.NewFile(uintptr(fd), child), nil
}

func verifyEmptyLocalISOStore(root *os.File, id string) error {
	directory, err := openLocalISOSource(root)
	if err != nil {
		return err
	}
	defer directory.Close()
	if !localISODirectoryOwned(int(directory.Fd()), id) {
		return ErrLocalDatastoreInUse
	}
	return verifyEmptyISODirectory(directory, "", id)
}

func verifyEmptyISODirectory(directory *os.File, subdir, id string) error {
	if subdir == ".uploads" || subdir == ".downloads" {
		var info unix.Stat_t
		if err := unix.Fstat(int(directory.Fd()), &info); err != nil || info.Uid != 0 || info.Mode&0777 != 0700 {
			return errors.Join(ErrLocalDatastoreInUse, err)
		}
	}
	for {
		names, err := directory.Readdirnames(1)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := names[0]
		switch subdir {
		case "":
			if name != ".catalog" && name != ".downloads" && name != ".uploads" {
				return ErrLocalDatastoreInUse
			}
		case ".catalog":
			if name != ".downloads" {
				return ErrLocalDatastoreInUse
			}
		case ".uploads":
			if !completedISOUploadReceipt(directory, name, id) {
				return ErrLocalDatastoreInUse
			}
			continue
		case ".downloads":
			if !completedISODownloadReceipt(directory, name) {
				return ErrLocalDatastoreInUse
			}
			continue
		default:
			return ErrLocalDatastoreInUse
		}
		child, err := openISOChild(directory, name)
		if err != nil {
			return ErrLocalDatastoreInUse
		}
		err = verifyEmptyISODirectory(child, name, id)
		child.Close()
		if err != nil {
			return err
		}
	}
}

// Completed receipts stay on disk for replay. Any staging file,
// incomplete receipt or unknown entry still prevents detaching the datastore.
func readISOReceipt(directory *os.File, name string, receipt any) bool {
	jobID, ok := strings.CutSuffix(name, ".json")
	if !ok || !localDatastoreUUID.MatchString(jobID) {
		return false
	}
	fd, err := unix.Openat(int(directory.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil || info.Uid != 0 || info.Nlink != 1 ||
		info.Mode&(unix.S_IFMT|0777) != unix.S_IFREG|0600 || info.Size <= 0 || info.Size > 8192 {
		return false
	}
	decoder := json.NewDecoder(io.LimitReader(file, 8193))
	return decoder.Decode(receipt) == nil && decoder.Decode(new(any)) == io.EOF
}

func completedISODownloadReceipt(directory *os.File, name string) bool {
	var receipt struct {
		Request, SHA256 string
	}
	if !readISOReceipt(directory, name, &receipt) {
		return false
	}
	for _, digest := range []string{receipt.Request, receipt.SHA256} {
		if len(digest) != 64 {
			return false
		}
		if _, err := hex.DecodeString(digest); err != nil {
			return false
		}
	}
	return true
}

func completedISOUploadReceipt(directory *os.File, name, id string) bool {
	var receipt struct {
		Request struct {
			Action, Name, StorageID string
			Size                    int64
		}
		Status struct {
			Size, Offset int64
			Result       *struct {
				Name, StorageID, Policy string
				Bytes                   int64
			}
		}
	}
	if !readISOReceipt(directory, name, &receipt) {
		return false
	}
	request, status := receipt.Request, receipt.Status
	return request.Action == "begin" && request.Name != "" && request.StorageID == id &&
		request.Size >= 17*2048 && request.Size%2048 == 0 && status.Size == request.Size &&
		status.Offset == status.Size && status.Result != nil && status.Result.Policy == "PERMANENT" &&
		status.Result.StorageID == id && status.Result.Name == request.Name && status.Result.Bytes == status.Size
}

// VerifyLocalISOStoreSource is called by systemd before the bind mount.
func VerifyLocalISOStoreSource(name string) error {
	definition, err := readLocalDatastore(localDatastoreConfig, name)
	if err != nil {
		return errors.Join(ErrLocalISOStore, err)
	}
	root, err := openVerifiedISODataMount(definition)
	if err != nil {
		return err
	}
	defer root.Close()
	directory, err := openLocalISOSource(root)
	if err != nil {
		return err
	}
	defer directory.Close()
	if !localISODirectoryOwned(int(directory.Fd()), definition.Source.UUID) {
		return ErrLocalISOStore
	}
	return nil
}

func generateLocalISOStoreUnits(destination, wanted string, definition localDatastoreDefinition) error {
	name, id := definition.Name, definition.Source.UUID
	datastore := localDatastoreUnit(name)
	check := "bbh-local-iso-check-" + name + ".service"
	unit := localISOStoreUnit(id)
	source := filepath.Join(localDatastoreRoot, name, localISOStoreDirectory)
	checkBody := fmt.Sprintf("[Unit]\nDescription=Verify BBHyper ISO storage %s\nDefaultDependencies=no\n"+
		"Requires=%s\nAfter=%s\nConditionPathIsDirectory=%s\n"+
		"Conflicts=shutdown.target\nBefore=shutdown.target\n\n"+
		"[Service]\nType=oneshot\nExecStart=/usr/lib/bbhyper/bbhyper-compute verify-local-iso-store %s\n"+
		"TimeoutStartSec=10s\nNoNewPrivileges=yes\nProtectSystem=strict\nProtectHome=yes\n",
		name, datastore, datastore, source, name)
	if err := os.WriteFile(filepath.Join(destination, check), []byte(checkBody), 0644); err != nil {
		return err
	}
	body := fmt.Sprintf("[Unit]\nDescription=BBHyper ISO storage %s\nBindsTo=%s\nRequires=%s\nAfter=%s %s\n"+
		"Before=bbh-init.service\nConditionPathIsDirectory=%s\nJobTimeoutSec=30s\n\n"+
		"[Mount]\nWhat=%s\nWhere=%s\nType=none\nOptions=bind,nosuid,nodev,noexec\nDirectoryMode=0755\n",
		name, datastore, check, datastore, check, source, source, ManagedISOStorePath(id))
	if err := os.WriteFile(filepath.Join(destination, unit), []byte(body), 0644); err != nil {
		return err
	}
	if err := os.Symlink("../"+unit, filepath.Join(wanted, unit)); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}
