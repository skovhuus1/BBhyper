package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	repositoryName = "bbhyper-backup.json"
	manifestName   = "manifest.json"
	sealName       = "manifest.sha256"
	maxManifest    = 64 << 10
)

var repositoryMarker = []byte("{\"format\":\"bbhyper-backup\",\"version\":1}\n")
var replicaRepositoryMarker = []byte("{\"format\":\"bbhyper-local-disk-replica\",\"version\":1}\n")

type Repository struct {
	root    *os.Root
	dir     *os.File
	replica bool
}

func Initialize(path string) error {
	repository, err := openDirectory(path)
	if err != nil {
		return err
	}
	defer repository.Close()
	return initializeRepository(repository)
}

func initializeRepository(repository *Repository) error {
	if err := repository.checkFormat(); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	entries, err := repository.root.Open(".")
	if err != nil {
		return err
	}
	_, readErr := entries.ReadDir(1)
	entries.Close()
	if !errors.Is(readErr, io.EOF) {
		if readErr == nil && repository.checkFormat() == nil {
			return nil
		}
		return fmt.Errorf("%w: initialize an empty private directory", ErrRepository)
	}
	err = publishMetadata(repository.dir, repositoryName, repository.formatMarker())
	if errors.Is(err, os.ErrExist) {
		return repository.checkFormat()
	}
	return err
}

func publishMetadata(directory *os.File, name string, data []byte) error {
	fd, err := unix.Openat(int(directory.Fd()), ".", unix.O_TMPFILE|unix.O_RDWR|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), "backup repository metadata")
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return err
	}
	return publishFile(directory, name, file)
}

func publishFile(directory *os.File, name string, file *os.File) error {
	if err := file.Sync(); err != nil {
		return err
	}
	path := fmt.Sprintf("/proc/self/fd/%d", file.Fd())
	if err := unix.Linkat(unix.AT_FDCWD, path, int(directory.Fd()), name, unix.AT_SYMLINK_FOLLOW); err != nil {
		return err
	}
	return directory.Sync()
}

func OpenRepository(path string) (*Repository, error) {
	repository, err := openDirectory(path)
	if err != nil {
		return nil, err
	}
	if err := repository.checkFormat(); err != nil {
		repository.Close()
		return nil, fmt.Errorf("%w: %w", ErrRepository, err)
	}
	if _, err := repository.capacityLimit(); err != nil {
		repository.Close()
		return nil, fmt.Errorf("%w: %w", ErrRepository, err)
	}
	return repository, nil
}

func openDirectory(path string) (*Repository, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("%w: use an absolute path", ErrRepository)
	}
	entry, err := os.Lstat(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	dir, err := privateDirectory(root)
	if err != nil {
		root.Close()
		return nil, err
	}
	info, err := dir.Stat()
	if err != nil || !entry.IsDir() || !os.SameFile(entry, info) {
		dir.Close()
		root.Close()
		return nil, ErrRepository
	}
	return &Repository{root: root, dir: dir}, nil
}

func privateDirectory(root *os.Root) (*os.File, error) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	if _, err := privateStat(dir, unix.S_IFDIR); err != nil {
		dir.Close()
		return nil, err
	}
	return dir, nil
}

func (r *Repository) checkFormat() error {
	data, err := readMetadata(r.root, repositoryName, 1024)
	if err != nil {
		return err
	}
	if !bytes.Equal(data, r.formatMarker()) {
		return ErrRepository
	}
	return nil
}

func (r *Repository) formatMarker() []byte {
	if r.replica {
		return replicaRepositoryMarker
	}
	return repositoryMarker
}

func (r *Repository) Close() {
	r.dir.Close()
	r.root.Close()
}

func (r *Repository) lock(operation int) (*os.File, error) {
	lock, err := r.root.Open(".")
	if err != nil {
		return nil, err
	}
	if err := tryBackupLock(lock, operation); err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}

// The repository marker carries read leases separately from the writer lock.
// Staging a backup can read its previous point while holding the writer lock.
func (r *Repository) lockReaders(operation int) (_ *os.File, err error) {
	access := os.O_RDONLY
	if operation == unix.LOCK_EX {
		access = os.O_RDWR
	}
	marker, err := r.root.OpenFile(repositoryName, access|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			marker.Close()
		}
	}()
	if err := tryBackupLock(marker, operation); err != nil {
		return nil, err
	}
	data, err := readMetadataFile(marker, 1024)
	if err != nil || !bytes.Equal(data, r.formatMarker()) {
		return nil, ErrRepository
	}
	return marker, nil
}

func tryBackupLock(file *os.File, operation int) error {
	err := unix.Flock(int(file.Fd()), operation|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return ErrBusy
	}
	return err
}

type Stage struct {
	repository        *Repository
	root              *os.Root
	dir               *os.File
	lock              *os.File
	id, name          string
	sealed            bool
	published         bool
	chunkBytes        uint64
	chunkSourceBytes  uint64
	chunkWrittenBytes uint64
	capacityBytes     uint64
	reservedBytes     uint64
	newChunks         []string
}

func (r *Repository) FilesystemDevice() (uint64, error) {
	var info unix.Stat_t
	if err := unix.Fstat(int(r.dir.Fd()), &info); err != nil {
		return 0, err
	}
	return uint64(info.Dev), nil
}

// CheckpointNamespace scopes QEMU bitmap names to this repository. A moved
// repository can always start again with a full safety copy.
func (r *Repository) CheckpointNamespace() (string, error) {
	var info unix.Stat_t
	if err := unix.Fstat(int(r.dir.Fd()), &info); err != nil {
		return "", err
	}
	digest := sha256.Sum256(fmt.Appendf(nil, "%d:%d", info.Dev, info.Ino))
	return fmt.Sprintf("%x", digest[:8]), nil
}

func (s *Stage) ChunkedDiskStoredBytes() uint64 { return s.chunkBytes }

// ChunkTransferBytes reports source bytes read for completed disk indexes and
// the compressed bytes newly written to the chunk store in this transaction.
func (s *Stage) ChunkTransferBytes() (source, written uint64) {
	return s.chunkSourceBytes, s.chunkWrittenBytes
}

func (r *Repository) Begin(id string) (*Stage, error) {
	return r.BeginWithContext(context.Background(), id)
}

func (r *Repository) BeginWithContext(ctx context.Context, id string) (_ *Stage, err error) {
	if !ValidID(id) {
		return nil, ErrRepository
	}
	lock, err := r.lock(unix.LOCK_EX)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			lock.Close()
		}
	}()
	if _, err := r.root.Lstat(id); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = os.ErrExist
		}
		return nil, err
	}
	if _, err := r.root.Lstat(retiredPointPrefix + id); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = ErrBusy
		}
		return nil, err
	}
	name := ".partial-" + id
	var entry unix.Stat_t
	if err := unix.Fstatat(int(r.dir.Fd()), name, &entry, unix.AT_SYMLINK_NOFOLLOW); err == nil {
		if entry.Mode&unix.S_IFMT != unix.S_IFDIR || entry.Mode&0077 != 0 || entry.Uid != 0 {
			return nil, ErrRepository
		}
		if err := r.root.RemoveAll(name); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var used uint64
	capacity, err := r.capacityLimit()
	if err != nil {
		return nil, err
	}
	if capacity != 0 {
		used, err = storedBackupBytes(ctx, r.root)
		if err != nil {
			return nil, err
		}
		if used >= capacity {
			return nil, ErrRepositoryCapacity
		}
	}
	if err := r.root.Mkdir(name, 0700); err != nil {
		return nil, err
	}
	root, err := r.root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	dir, err := privateDirectory(root)
	if err != nil {
		root.Close()
		return nil, err
	}
	return &Stage{repository: r, root: root, dir: dir, lock: lock, id: id, name: name, capacityBytes: capacity, reservedBytes: used}, nil
}

func (s *Stage) Root() *os.Root { return s.root }

func (s *Stage) DiskPath() string { return fmt.Sprintf("/proc/self/fd/%d/%s", s.dir.Fd(), DiskName) }

func (s *Stage) Seal(m Manifest) (RecoveryPoint, error) {
	if s.sealed || m.ID != s.id || !m.Valid() {
		return RecoveryPoint{}, ErrIntegrity
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return RecoveryPoint{}, err
	}
	digest, err := s.sealManifest(raw)
	if err != nil {
		return RecoveryPoint{}, err
	}
	return RecoveryPoint{Manifest: m, SHA256: digest}, nil
}

// sealManifest writes either a newly encoded manifest or the exact bytes
// already validated by OpenPoint for a repository-to-repository copy.
func (s *Stage) sealManifest(raw []byte) (string, error) {
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	if err := s.reserveCapacity(uint64(len(raw) + len(digest))); err != nil {
		return "", err
	}
	if err := writeMetadata(s.root, manifestName, raw); err != nil {
		return "", err
	}
	if err := writeMetadata(s.root, sealName, []byte(digest)); err != nil {
		return "", err
	}
	if err := s.dir.Sync(); err != nil {
		return "", err
	}
	s.sealed = true
	return digest, nil
}

func (s *Stage) Publish() error {
	if !s.sealed || s.published {
		return ErrIntegrity
	}
	if s.capacityBytes != 0 {
		used, err := storedBackupBytes(context.Background(), s.repository.root)
		if err != nil {
			return err
		}
		if used > s.capacityBytes {
			return ErrRepositoryCapacity
		}
	}
	fd := int(s.repository.dir.Fd())
	if err := unix.Renameat2(fd, s.name, fd, s.id, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	s.published = true
	return s.repository.dir.Sync()
}

func (s *Stage) Close() {
	s.dir.Close()
	s.root.Close()
	if !s.published {
		_ = s.repository.root.RemoveAll(s.name)
		for _, chunk := range s.newChunks {
			_ = s.repository.root.Remove(filepath.Join(chunkDirectory, chunk[:2], chunk))
		}
	}
	s.lock.Close()
}

type Point struct {
	RecoveryPoint
	root        *os.Root
	rawManifest []byte
	chunks      *os.Root
	dir         *os.File
	lease       *os.File
}

func (r *Repository) OpenPoint(id string) (*Point, error) {
	if !ValidID(id) {
		return nil, ErrRepository
	}
	lease, err := r.lockReaders(unix.LOCK_SH)
	if err != nil {
		return nil, err
	}
	point, err := r.openPointDirectory(id, id)
	if err != nil {
		lease.Close()
		return nil, err
	}
	point.lease = lease
	return point, nil
}

// The caller holds a repository reader lease until it closes the point.
func (r *Repository) openPointDirectory(id, name string) (_ *Point, err error) {
	entry, err := r.root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !entry.IsDir() {
		return nil, ErrIntegrity
	}
	root, err := r.root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			root.Close()
		}
	}()
	dir, err := privateDirectory(root)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			dir.Close()
		}
	}()
	current, err := dir.Stat()
	if err != nil || !os.SameFile(entry, current) {
		return nil, ErrIntegrity
	}
	raw, err := readMetadata(root, manifestName, maxManifest)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrIntegrity, err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	seal, err := readMetadata(root, sealName, 64)
	if err != nil || digest != string(seal) {
		return nil, fmt.Errorf("%w: manifest checksum for %s", ErrIntegrity, id)
	}
	manifest, err := decodePointManifest(id, raw)
	if err != nil {
		return nil, err
	}
	point := &Point{RecoveryPoint: RecoveryPoint{Manifest: manifest, SHA256: digest}, root: root, rawManifest: raw, dir: dir}
	if manifest.UsesChunkedStorage() {
		point.chunks, err = openChunkDirectory(r.root, chunkDirectory, false)
		if err != nil {
			return nil, fmt.Errorf("%w: open disk chunks: %w", ErrIntegrity, err)
		}
	}
	return point, nil
}

func decodePointManifest(id string, raw []byte) (Manifest, error) {
	var manifest Manifest
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&manifest) != nil || decoder.Decode(new(any)) != io.EOF || manifest.ID != id || !manifest.Valid() {
		return Manifest{}, ErrIntegrity
	}
	return manifest, nil
}

func (p *Point) Close() {
	if p.chunks != nil {
		_ = p.chunks.Close()
	}
	_ = p.root.Close()
	_ = p.dir.Close()
	if p.lease != nil {
		_ = p.lease.Close()
	}
}

func (r *Repository) pointIDs() ([]string, error) {
	dir, err := r.root.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if ValidID(entry.Name()) {
			ids = append(ids, entry.Name())
		}
	}
	return ids, nil
}

func (r *Repository) List() ([]RecoveryPoint, error) {
	lease, err := r.lockReaders(unix.LOCK_SH)
	if err != nil {
		return nil, err
	}
	defer lease.Close()
	ids, err := r.pointIDs()
	if err != nil {
		return nil, err
	}
	points := make([]RecoveryPoint, 0, len(ids))
	for _, id := range ids {
		point, err := r.openPointDirectory(id, id)
		if err != nil {
			return nil, fmt.Errorf("recovery point %s: %w", id, err)
		}
		points = append(points, point.RecoveryPoint)
		point.Close()
	}
	slices.SortFunc(points, func(a, b RecoveryPoint) int {
		if order := b.Manifest.CreatedAt.Compare(a.Manifest.CreatedAt); order != 0 {
			return order
		}
		return strings.Compare(a.Manifest.ID, b.Manifest.ID)
	})
	return points, nil
}

func (p *Point) Verify(ctx context.Context) error {
	for _, entry := range p.Manifest.Files {
		if capacity, indexed := p.Manifest.IndexedDiskCapacity(entry.Name); indexed {
			if err := p.readDiskChunks(ctx, entry.Name, capacity, func(int64, []byte) error { return nil }); err != nil {
				return err
			}
			continue
		}
		file, err := p.OpenVerified(ctx, entry)
		if err != nil {
			return err
		}
		file.Close()
	}
	return nil
}

func (p *Point) OpenVerified(ctx context.Context, expected File) (*os.File, error) {
	if !validFileName(expected.Name) {
		return nil, ErrIntegrity
	}
	file, err := p.root.OpenFile(expected.Name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrIntegrity, expected.Name, err)
	}
	actual, err := fingerprint(ctx, file, expected.Name)
	if err != nil {
		file.Close()
		return nil, fmt.Errorf("%w: %s: %w", ErrIntegrity, expected.Name, err)
	}
	if actual != expected {
		file.Close()
		return nil, fmt.Errorf("%w: checksum or size for %s", ErrIntegrity, expected.Name)
	}
	return file, nil
}

func CheckFile(ctx context.Context, file *os.File, expected File) error {
	actual, err := fingerprint(ctx, file, expected.Name)
	if err != nil {
		return err
	}
	if actual != expected {
		return fmt.Errorf("%w: checksum or size for %s", ErrIntegrity, expected.Name)
	}
	return nil
}

func (s *Stage) Fingerprint(ctx context.Context, name string) (File, error) {
	if !validFileName(name) {
		return File{}, ErrIntegrity
	}
	file, err := s.root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return File{}, err
	}
	defer file.Close()
	return fingerprint(ctx, file, name)
}

func privateStat(file *os.File, kind uint32) (unix.Stat_t, error) {
	var stat unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &stat); err != nil {
		return stat, err
	}
	if stat.Mode&unix.S_IFMT != kind || stat.Uid != 0 || stat.Mode&0077 != 0 {
		return stat, ErrRepository
	}
	return stat, nil
}

func fingerprint(ctx context.Context, file *os.File, name string) (File, error) {
	stat, err := privateStat(file, unix.S_IFREG)
	if err != nil {
		return File{}, err
	}
	digest := sha256.New()
	n, err := Copy(ctx, digest, io.NewSectionReader(file, 0, stat.Size))
	if err != nil {
		return File{}, err
	}
	after, err := privateStat(file, unix.S_IFREG)
	if err != nil || n != stat.Size || after.Size != stat.Size || after.Mtim != stat.Mtim || after.Ctim != stat.Ctim {
		return File{}, ErrIntegrity
	}
	return File{Name: name, Bytes: n, SHA256: fmt.Sprintf("%x", digest.Sum(nil))}, nil
}

type contextReader struct {
	ctx context.Context
	io.Reader
}

func (r contextReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.Reader.Read(b)
	if n > 0 {
		if e := paceTransfer(r.ctx, n); e != nil {
			return 0, e
		}
	}
	return n, err
}

func Copy(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	return io.Copy(dst, contextReader{ctx, src})
}

func readMetadata(root *os.Root, name string, limit int64) ([]byte, error) {
	file, err := root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return readMetadataFile(file, limit)
}

func readMetadataFile(file *os.File, limit int64) ([]byte, error) {
	info, err := privateStat(file, unix.S_IFREG)
	if err != nil || info.Size > limit {
		return nil, ErrIntegrity
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) != info.Size {
		return nil, ErrIntegrity
	}
	return data, nil
}

func writeMetadata(root *os.Root, name string, data []byte) error {
	file, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return err
	}
	return file.Sync()
}
