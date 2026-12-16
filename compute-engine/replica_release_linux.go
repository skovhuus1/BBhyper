package compute

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"path/filepath"
	"strings"
	"virtualization-platform/cluster-engine"
)

// Only the local administrator CLI may select a separate replica disk.
// The remote rollout protocol stays restricted to shared images.
func ControlReplicaRelease(ctx context.Context, r RolloutMove) (RolloutMove, error) {
	if r.Phase != "release" || r.Automatic || r.Live || !r.Valid() {
		return RolloutMove{}, ErrFailoverDefinition
	}
	return controlMove(ctx, r, true)
}

type replicaFence struct {
	rolloutFence
	source, stage, dir *os.File
	size               uint64
}

func openReplicaFence(r RolloutMove, source *os.File, size uint64) (*replicaFence, error) {
	path := filepath.Join("/mnt/bbhyper-replicas", r.Target, r.VM.ID)
	fd, e := unix.Openat2(unix.AT_FDCWD, path, &unix.OpenHow{Flags: unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS})
	if e != nil {
		return nil, e
	}
	dir := os.NewFile(uintptr(fd), path)
	target, e := unix.Openat(fd, "disk.qcow2", unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if e != nil {
		dir.Close()
		return nil, e
	}
	f := &replicaFence{rolloutFence: rolloutFence{r, os.NewFile(uintptr(target), "disk.qcow2")}, source: source, dir: dir, size: size}
	var a, b unix.Stat_t
	if unix.Fstat(int(source.Fd()), &a) != nil || unix.Fstat(target, &b) != nil || !validReplicaOwner(b) || b.Nlink != 1 || a.Nlink != 1 || a.Dev == b.Dev && a.Ino == b.Ino {
		f.close()
		return nil, ErrFailoverStorage
	}
	return f, nil
}

// A DynamicUser disk must be accessible to its dedicated owner. A root-only
// replica would pass data verification but be unusable after the handoff.
func validReplicaOwner(st unix.Stat_t) bool {
	return st.Mode&unix.S_IFMT == unix.S_IFREG && st.Uid != 0 && st.Mode&0600 == 0600 && st.Mode&0022 == 0
}

func (f *replicaFence) close() {
	if f.stage != nil {
		f.stage.Close()
	}
	f.disk.Close()
	f.dir.Close()
}
func replicaEqual(ctx context.Context, a, b *os.File) error {
	x, y := make([]byte, 1024*1024), make([]byte, 1024*1024)
	for off := int64(0); ; {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, e := a.ReadAt(x, off)
		m, err := b.ReadAt(y, off)
		if n != m || e != err || !bytes.Equal(x[:n], y[:m]) {
			return ErrFailoverStorage
		}
		if e == io.EOF {
			return nil
		}
		if e != nil {
			return e
		}
		off += int64(n)
	}
}

// The quorum has suspended start permits before Fence runs. Both previous
// images and the published image remain locked until the quorum commit.
func (f *replicaFence) Fence(ctx context.Context, m cluster.Handoff) (cluster.FenceProof, error) {
	var empty cluster.FenceProof
	if e := lockRolloutWriter(f.source, false); e != nil {
		return empty, e
	}
	if e := f.source.Sync(); e != nil {
		return empty, e
	}
	proof, e := f.rolloutFence.Fence(ctx, m)
	if e != nil {
		return empty, e
	}
	src, e := f.source.Stat()
	if e != nil {
		return empty, e
	}
	header := recoveryQCOW2Header(f.source, src.Size())
	if header.Header != "standalone" || header.Dirty || header.Corrupt || header.VirtualBytes != f.size {
		return empty, ErrFailoverStorage
	}
	var target unix.Stat_t
	if e = unix.Fstat(int(f.disk.Fd()), &target); e != nil || !validReplicaOwner(target) {
		return empty, ErrFailoverStorage
	}
	dir := int(f.dir.Fd())
	attribute := fmt.Sprintf("%s.%d", rolloutAttribute, (m.Previous.Generation+1)%2)
	var nonce [32]byte
	n, e := unix.Fgetxattr(int(f.disk.Fd()), attribute, nonce[:])
	if e != nil || n != 32 {
		return empty, ErrFailoverStorage
	}
	name := ".prior-" + m.ID + "-" + rand.Text()
	fd, e := unix.Openat(dir, name, unix.O_CREAT|unix.O_EXCL|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if e != nil {
		return empty, e
	}
	f.stage = os.NewFile(uintptr(fd), name)
	published := false
	defer func() {
		if !published {
			_ = unix.Unlinkat(dir, name, 0)
		}
	}()
	if e = lockRolloutWriter(f.stage, false); e != nil {
		return empty, e
	}
	if e = copyStoppedLocalDisk(ctx, f.source, f.stage, m.Previous.VM.ID, ""); e != nil {
		return empty, e
	}
	if e = replicaEqual(ctx, f.source, f.stage); e != nil {
		return empty, e
	}
	if e = unix.Fchown(fd, int(target.Uid), int(target.Gid)); e != nil {
		return empty, e
	}
	if e = copyCheckpointSlots(f.source, f.stage); e != nil {
		return empty, e
	}
	if e = unix.Fsetxattr(fd, attribute, nonce[:], 0); e != nil {
		return empty, e
	}
	if e = f.stage.Sync(); e != nil {
		return empty, e
	}
	check, e := rolloutChallenge(f.stage, m.ID, m.Previous.Generation+1, false)
	if e != nil || check != f.r.Challenge {
		return empty, ErrFailoverStorage
	}
	matches := func(name string, file *os.File) bool {
		var a, b unix.Stat_t
		return unix.Fstatat(dir, name, &a, unix.AT_SYMLINK_NOFOLLOW) == nil && unix.Fstat(int(file.Fd()), &b) == nil && a.Dev == b.Dev && a.Ino == b.Ino && b.Nlink == 1 && validReplicaOwner(a) && a.Uid == target.Uid && a.Gid == target.Gid
	}
	if !matches(name, f.stage) || !matches("disk.qcow2", f.disk) {
		return empty, ErrFailoverStorage
	}
	if e = unix.Renameat2(dir, name, dir, "disk.qcow2", unix.RENAME_EXCHANGE); e != nil {
		return empty, e
	}
	published = true
	if e = f.dir.Sync(); e != nil {
		return empty, e
	}
	if !matches("disk.qcow2", f.stage) || !matches(name, f.disk) {
		return empty, ErrFailoverStorage
	}
	return proof, nil
}

// Checkpoint data lives inside QCOW2, but the committed slot is a trusted
// attribute. Never propagate unrelated attributes or source ownership proofs.
func copyCheckpointSlots(src, dst *os.File) error {
	const prefix = "trusted.bbhyper.ft."
	var buf [65536]byte
	n, e := unix.Flistxattr(int(src.Fd()), buf[:])
	if e != nil {
		return e
	}
	for _, key := range strings.Split(string(buf[:n]), "\x00") {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		if !ValidMediaDigest(strings.TrimPrefix(key, prefix)) {
			return ErrFailoverStorage
		}
		var slot [1]byte
		if n, e := unix.Fgetxattr(int(src.Fd()), key, slot[:]); e != nil || n != 1 || slot[0] > 1 {
			return ErrFailoverStorage
		}
		if e = unix.Fsetxattr(int(dst.Fd()), key, slot[:], unix.XATTR_CREATE); e != nil {
			return e
		}
	}
	return nil
}
