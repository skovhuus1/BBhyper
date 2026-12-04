package backup

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

type GarbageCollectionResult struct {
	RemovedChunks      uint64 `json:"removedChunks"`
	RemovedStoredBytes uint64 `json:"removedStoredBytes"`
}

type chunkMarkShard struct {
	file   *os.File
	buffer *bufio.Writer
}

type chunkMarks struct {
	directory string
	shards    [256]chunkMarkShard
}

func (marks *chunkMarks) add(id chunkID) error {
	shard := &marks.shards[id[0]]
	if shard.file == nil {
		file, err := os.OpenFile(filepath.Join(marks.directory, fmt.Sprintf("%02x", id[0])), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		shard.file, shard.buffer = file, bufio.NewWriterSize(file, 16<<10)
	}
	_, err := shard.buffer.Write(id[:])
	return err
}

func (marks *chunkMarks) read(ctx context.Context, index byte) (map[chunkID]struct{}, error) {
	shard := &marks.shards[index]
	if shard.file == nil {
		return nil, nil
	}
	if err := shard.buffer.Flush(); err != nil {
		return nil, err
	}
	if _, err := shard.file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	reader := bufio.NewReader(shard.file)
	live := make(map[chunkID]struct{})
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var id chunkID
		if _, err := io.ReadFull(reader, id[:]); err != nil {
			if err == io.EOF {
				return live, nil
			}
			return nil, err
		}
		if id[0] != index {
			return nil, ErrIntegrity
		}
		live[id] = struct{}{}
	}
}

func (marks *chunkMarks) close() {
	for index := range marks.shards {
		if file := marks.shards[index].file; file != nil {
			_ = file.Close()
		}
	}
	_ = os.RemoveAll(marks.directory)
}

// CollectUnreferencedChunks validates every published index while excluding
// repository writers. It builds the complete deletion list before unlinking
// anything and never modifies a published recovery point.
func (r *Repository) CollectUnreferencedChunks(ctx context.Context) (GarbageCollectionResult, error) {
	lock, err := r.lock(unix.LOCK_EX)
	if err != nil {
		return GarbageCollectionResult{}, err
	}
	defer lock.Close()
	if _, err := r.root.Lstat(retentionJournalName); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = ErrBusy
		}
		return GarbageCollectionResult{}, err
	}
	return r.collectUnreferencedChunks(ctx)
}

func (r *Repository) collectUnreferencedChunks(ctx context.Context) (GarbageCollectionResult, error) {
	directory, err := os.MkdirTemp("", "bbhyper-chunk-marks-")
	if err != nil {
		return GarbageCollectionResult{}, err
	}
	marks := &chunkMarks{directory: directory}
	defer marks.close()
	if err := r.markPublishedChunks(ctx, marks); err != nil {
		return GarbageCollectionResult{}, err
	}
	store, err := openChunkDirectory(r.root, chunkDirectory, false)
	if errors.Is(err, os.ErrNotExist) {
		return GarbageCollectionResult{}, nil
	}
	if err != nil {
		return GarbageCollectionResult{}, err
	}
	defer store.Close()

	garbage, err := os.CreateTemp(directory, "garbage-")
	if err != nil {
		return GarbageCollectionResult{}, err
	}
	defer garbage.Close()
	writer := bufio.NewWriter(garbage)
	if err := findUnreferencedChunks(ctx, store, marks, writer); err != nil {
		return GarbageCollectionResult{}, err
	}
	if err := writer.Flush(); err != nil {
		return GarbageCollectionResult{}, err
	}
	if _, err := garbage.Seek(0, io.SeekStart); err != nil {
		return GarbageCollectionResult{}, err
	}
	return sweepUnreferencedChunks(ctx, store, bufio.NewReader(garbage))
}

func (r *Repository) markPublishedChunks(ctx context.Context, marks *chunkMarks) error {
	ids, err := r.pointIDs()
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		point, err := r.OpenPoint(id)
		if err != nil {
			return err
		}
		if point.Manifest.Version == ChunkedVersion {
			err = point.walkDiskIndex(ctx, func(_ int64, _ int, id chunkID) error {
				return marks.add(id)
			})
		}
		point.Close()
		if err != nil {
			return fmt.Errorf("index of recovery point %s: %w", id, err)
		}
	}
	return nil
}

func findUnreferencedChunks(ctx context.Context, store *os.Root, marks *chunkMarks, garbage io.Writer) error {
	dir, err := store.Open(".")
	if err != nil {
		return err
	}
	entries, err := dir.ReadDir(-1)
	dir.Close()
	if err != nil {
		return err
	}
	var found [256]bool
	for _, entry := range entries {
		name := entry.Name()
		code, err := hex.DecodeString(name)
		if err != nil || len(code) != 1 || hex.EncodeToString(code) != name || !entry.IsDir() {
			return ErrIntegrity
		}
		index := code[0]
		found[index] = true
		live, err := marks.read(ctx, index)
		if err != nil {
			return err
		}
		if err := findOrphansInShard(ctx, store, name, live, garbage); err != nil {
			return fmt.Errorf("disk chunk shard %s: %w", name, err)
		}
	}
	for index, shard := range marks.shards {
		if shard.file != nil && !found[index] {
			return fmt.Errorf("%w: missing disk chunk shard %02x", ErrIntegrity, index)
		}
	}
	return nil
}

func findOrphansInShard(ctx context.Context, store *os.Root, name string, live map[chunkID]struct{}, garbage io.Writer) error {
	shard, err := openChunkDirectory(store, name, false)
	if err != nil {
		return err
	}
	defer shard.Close()
	dir, err := shard.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	for {
		entries, err := dir.ReadDir(256)
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			var id chunkID
			if chunk := entry.Name(); len(chunk) != 64 || chunk[:2] != name || !digestPattern.MatchString(chunk) {
				return ErrIntegrity
			}
			if _, err := hex.Decode(id[:], []byte(entry.Name())); err != nil {
				return ErrIntegrity
			}
			size, err := storedChunkSize(dir, entry.Name())
			if err != nil {
				return err
			}
			if _, ok := live[id]; ok {
				delete(live, id)
				continue
			}
			var record [40]byte
			copy(record[:32], id[:])
			binary.BigEndian.PutUint64(record[32:], size)
			if _, err := garbage.Write(record[:]); err != nil {
				return err
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	if len(live) != 0 {
		return fmt.Errorf("%w: %d referenced disk chunks are missing", ErrIntegrity, len(live))
	}
	return nil
}

func storedChunkSize(directory *os.File, name string) (uint64, error) {
	var stat unix.Stat_t
	if err := unix.Fstatat(int(directory.Fd()), name, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return 0, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&0077 != 0 ||
		stat.Uid != 0 || stat.Size <= 0 || stat.Size > maxStoredChunk {
		return 0, ErrIntegrity
	}
	return uint64(stat.Size), nil
}

func sweepUnreferencedChunks(ctx context.Context, store *os.Root, garbage io.Reader) (result GarbageCollectionResult, err error) {
	var shardName string
	var directory *os.File
	flush := func() error {
		if directory == nil {
			return nil
		}
		err := errors.Join(directory.Sync(), directory.Close())
		directory = nil
		return err
	}
	defer func() { err = errors.Join(err, flush()) }()
	for {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		var record [40]byte
		if _, err := io.ReadFull(garbage, record[:]); err != nil {
			if err == io.EOF {
				return result, nil
			}
			return result, err
		}
		chunk := hex.EncodeToString(record[:32])
		if directory == nil || shardName != chunk[:2] {
			if err := flush(); err != nil {
				return result, err
			}
			shardName = chunk[:2]
			shard, err := openChunkDirectory(store, shardName, false)
			if err != nil {
				return result, err
			}
			directory, err = shard.Open(".")
			shard.Close()
			if err != nil {
				return result, err
			}
		}
		current, err := storedChunkSize(directory, chunk)
		if err != nil || current != binary.BigEndian.Uint64(record[32:]) {
			return result, errors.Join(ErrRetentionChanged, err)
		}
		if err := unix.Unlinkat(int(directory.Fd()), chunk, 0); err != nil {
			return result, err
		}
		result.RemovedChunks++
		result.RemovedStoredBytes += current
	}
}
