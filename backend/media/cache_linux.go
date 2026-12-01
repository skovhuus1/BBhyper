package media

import (
	"encoding/json"
	"errors"
	"os"

	"golang.org/x/sys/unix"
	"virtualization-platform/compute-engine"
)

const ownerAttribute = "user.bbhyper.iso-cache"
const pinAttribute = "user.bbhyper.iso-cache-pinned"

type cacheIdentity struct {
	Device   uint64 `json:"device"`
	Inode    uint64 `json:"inode"`
	Bytes    int64  `json:"bytes"`
	Modified int64  `json:"modified"`
}

type cacheOwner struct {
	CacheReference
	Identity cacheIdentity `json:"identity"`
}

func cacheFileIdentity(file *os.File) (cacheIdentity, bool, bool) {
	var stat unix.Stat_t
	if unix.Fstat(int(file.Fd()), &stat) != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG ||
		stat.Mode&0022 != 0 || stat.Uid != uint32(os.Geteuid()) || stat.Size <= 0 {
		return cacheIdentity{}, false, false
	}
	identity := cacheIdentity{
		Device: uint64(stat.Dev), Inode: uint64(stat.Ino), Bytes: stat.Size,
		Modified: stat.Mtim.Nano(),
	}
	return identity, stat.Nlink == 1, true
}

func registerOwnedCache(file *os.File, digest string) string {
	if existing, _ := ownedCache(file, digest); existing != "" {
		return existing
	}
	identity, singleLink, ok := cacheFileIdentity(file)
	if !ok || !singleLink || !ValidChecksum(digest) {
		return ""
	}
	record := cacheOwner{CacheReference: CacheReference{ID: compute.NewID(), SHA256: digest}, Identity: identity}
	body, err := json.Marshal(record)
	if err != nil || unix.Fsetxattr(int(file.Fd()), ownerAttribute, body, unix.XATTR_CREATE) != nil || file.Sync() != nil {
		return ""
	}
	return record.ID
}

func ownedCache(file *os.File, digest string) (string, bool) {
	identity, singleLink, ok := cacheFileIdentity(file)
	if !ok {
		return "", false
	}
	var data [512]byte
	size, err := unix.Fgetxattr(int(file.Fd()), ownerAttribute, data[:])
	if err != nil {
		return "", false
	}
	var record cacheOwner
	if json.Unmarshal(data[:size], &record) != nil || !record.Valid() || record.SHA256 != digest || record.Identity != identity {
		return "", false
	}
	if !singleLink {
		return record.ID, false
	}
	_, pinErr := unix.Fgetxattr(int(file.Fd()), pinAttribute, nil)
	return record.ID, errors.Is(pinErr, unix.ENODATA)
}

func pinOwnedCache(file *os.File) error {
	err := unix.Fsetxattr(int(file.Fd()), pinAttribute, []byte{1}, unix.XATTR_CREATE)
	if err != nil && !errors.Is(err, unix.EEXIST) {
		return err
	}
	return file.Sync()
}
