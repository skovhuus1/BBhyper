package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"os"

	"github.com/klauspost/compress/zstd"
	"golang.org/x/sys/unix"
)

const (
	chunkDirectory = ".chunks-v2"
	maxStoredChunk = DiskChunkBytes + (64 << 10)
)

type DiskRange struct {
	Offset uint64
	Length uint64
}

type chunkID [sha256.Size]byte

// WriteChunkedDisk consumes a stable view of the guest-visible disk. A base
// point must come from this repository and belong to the same VM. With a base,
// changed must be a complete set of modified byte ranges since that point.
func (s *Stage) WriteChunkedDisk(ctx context.Context, vmID string, virtualBytes uint64, disk io.ReaderAt, base *Point, changed []DiskRange) (File, error) {
	entry, stored, err := s.writeChunkedDisk(ctx, vmID, DiskIndexName, virtualBytes, disk, base, changed)
	if err == nil {
		s.chunkBytes = stored
	}
	return entry, err
}

// WriteChunkedDataDisk stores a data disk independently of the system disk.
// The base must contain an index for this exact data disk and capacity.
func (s *Stage) WriteChunkedDataDisk(ctx context.Context, vmID, diskID string, virtualBytes uint64,
	disk io.ReaderAt, base *Point, changed []DiskRange) (File, uint64, error) {
	if !ValidID(diskID) || diskID == vmID || virtualBytes%(1<<30) != 0 {
		return File{}, 0, ErrIntegrity
	}
	return s.writeChunkedDisk(ctx, vmID, dataDiskIndexName(diskID), virtualBytes, disk, base, changed)
}

func (s *Stage) writeChunkedDisk(ctx context.Context, vmID, name string, virtualBytes uint64, disk io.ReaderAt, base *Point, changed []DiskRange) (File, uint64, error) {
	if s.sealed || !ValidID(vmID) || virtualBytes == 0 || virtualBytes > math.MaxInt64 || virtualBytes%512 != 0 ||
		disk == nil || !validDiskRanges(changed, virtualBytes) {
		return File{}, 0, ErrIntegrity
	}
	if base == nil && len(changed) != 0 {
		return File{}, 0, ErrIntegrity
	}
	if err := s.reserveCapacity(uint64(diskIndexSize(virtualBytes))); err != nil {
		return File{}, 0, err
	}
	store, err := openChunkDirectory(s.repository.root, chunkDirectory, true)
	if err != nil {
		return File{}, 0, err
	}
	defer store.Close()

	var previous io.Reader
	var previousDigest hash.Hash
	var previousChecksum string
	if base != nil {
		if base.Manifest.VMID != vmID || !sameChunkStore(store, base.chunks) {
			return File{}, 0, ErrIntegrity
		}
		file, entry, err := base.openDiskIndex(ctx, name, virtualBytes)
		if err != nil {
			return File{}, 0, err
		}
		defer file.Close()
		digest := sha256.New()
		previous = io.TeeReader(file, digest)
		previousDigest = digest
		previousChecksum = entry.SHA256
	}
	encoder, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithEncoderLevel(zstd.SpeedFastest))
	if err != nil {
		return File{}, 0, err
	}
	defer encoder.Close()
	decoder, err := chunkDecoder()
	if err != nil {
		return File{}, 0, err
	}
	defer decoder.Close()

	fd, err := unix.Openat(int(s.dir.Fd()), ".", unix.O_TMPFILE|unix.O_RDWR|unix.O_CLOEXEC, 0600)
	if err != nil {
		return File{}, 0, err
	}
	index := os.NewFile(uintptr(fd), "unpublished backup disk index")
	defer index.Close()
	digest := sha256.New()
	output := io.MultiWriter(index, digest)
	block := make([]byte, DiskChunkBytes)
	scratch := make([]byte, DiskChunkBytes)
	checked := make(map[chunkID]int)
	var sourceBytes, storedBytes uint64
	for offset := uint64(0); offset < virtualBytes; offset += DiskChunkBytes {
		if err := ctx.Err(); err != nil {
			return File{}, 0, err
		}
		length := int(min(DiskChunkBytes, virtualBytes-offset))
		var id chunkID
		if previous != nil {
			if _, err := io.ReadFull(previous, id[:]); err != nil {
				return File{}, 0, errors.Join(ErrIntegrity, err)
			}
		}
		for len(changed) > 0 && changed[0].Offset+changed[0].Length <= offset {
			changed = changed[1:]
		}
		if previous == nil || len(changed) > 0 && changed[0].Offset < offset+uint64(length) {
			if err := paceTransfer(ctx, length); err != nil {
				return File{}, 0, err
			}
			data := block[:length]
			n, err := disk.ReadAt(data, int64(offset))
			if n != length || err != nil && !errors.Is(err, io.EOF) {
				return File{}, 0, errors.Join(io.ErrUnexpectedEOF, err)
			}
			sourceBytes += uint64(n)
			id = sha256.Sum256(data)
			if _, exists := checked[id]; !exists {
				size, err := s.storeDiskChunk(store, decoder, id, len(data), scratch, func() []byte { return encoder.EncodeAll(data, nil) })
				if err != nil {
					return File{}, 0, err
				}
				storedBytes += uint64(size)
				checked[id] = length
			}
		} else if _, exists := checked[id]; !exists {
			compressed, err := readStoredDiskChunk(store, id)
			if err != nil {
				return File{}, 0, err
			}
			if _, err := decompressDiskChunk(decoder, compressed, id, length, scratch); err != nil {
				return File{}, 0, err
			}
			storedBytes += uint64(len(compressed))
			checked[id] = length
		}
		if checked[id] != length {
			return File{}, 0, ErrIntegrity
		}
		if _, err := output.Write(id[:]); err != nil {
			return File{}, 0, err
		}
	}
	if err := ctx.Err(); err != nil {
		return File{}, 0, err
	}
	if previousDigest != nil && hex.EncodeToString(previousDigest.Sum(nil)) != previousChecksum {
		return File{}, 0, ErrIntegrity
	}
	if err := publishFile(s.dir, name, index); err != nil {
		return File{}, 0, err
	}
	s.chunkSourceBytes += sourceBytes
	return File{Name: name, Bytes: diskIndexSize(virtualBytes), SHA256: hex.EncodeToString(digest.Sum(nil))}, storedBytes, nil
}

func validDiskRanges(ranges []DiskRange, diskBytes uint64) bool {
	var end uint64
	for _, block := range ranges {
		if block.Length == 0 || block.Offset < end || block.Offset > diskBytes || block.Length > diskBytes-block.Offset {
			return false
		}
		end = block.Offset + block.Length
	}
	return true
}

func chunkDecoder() (*zstd.Decoder, error) {
	return zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(2*DiskChunkBytes),
		zstd.WithDecoderMaxWindow(DiskChunkBytes), zstd.WithDecodeAllCapLimit(true))
}

func openChunkDirectory(parent *os.Root, name string, create bool) (_ *os.Root, err error) {
	if create {
		if err := parent.Mkdir(name, 0700); err == nil {
			directory, err := parent.Open(".")
			if err != nil {
				return nil, err
			}
			if err := errors.Join(directory.Sync(), directory.Close()); err != nil {
				return nil, err
			}
		} else if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	entry, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !entry.IsDir() {
		return nil, ErrIntegrity
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			root.Close()
		}
	}()
	directory, err := privateDirectory(root)
	if err != nil {
		return nil, err
	}
	defer directory.Close()
	info, err := directory.Stat()
	if err != nil || !os.SameFile(entry, info) {
		return nil, errors.Join(ErrIntegrity, err)
	}
	return root, nil
}

func sameChunkStore(a, b *os.Root) bool {
	if b == nil {
		return false
	}
	first, err := a.Stat(".")
	if err != nil {
		return false
	}
	second, err := b.Stat(".")
	return err == nil && os.SameFile(first, second)
}

func (s *Stage) storeDiskChunk(store *os.Root, decoder *zstd.Decoder, id chunkID, length int, scratch []byte, encode func() []byte) (int, error) {
	name := hex.EncodeToString(id[:])
	shard, err := openChunkDirectory(store, name[:2], true)
	if err != nil {
		return 0, err
	}
	defer shard.Close()
	if _, err := shard.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return 0, err
		}
		compressed, err := readMetadata(shard, name, maxStoredChunk)
		if err != nil {
			return 0, fmt.Errorf("%w: read disk chunk %s: %w", ErrIntegrity, name, err)
		}
		_, err = decompressDiskChunk(decoder, compressed, id, length, scratch)
		return len(compressed), err
	}
	directory, err := shard.Open(".")
	if err != nil {
		return 0, err
	}
	defer directory.Close()
	data := encode()
	if err := s.reserveCapacity(uint64(len(data))); err != nil {
		return 0, err
	}
	err = publishMetadata(directory, name, data)
	if (s.capacityBytes != 0 || s.repository.replica) && !errors.Is(err, os.ErrExist) {
		// Also clean up if the link succeeded but its directory sync failed.
		s.newChunks = append(s.newChunks, name)
	}
	if err == nil {
		s.chunkWrittenBytes += uint64(len(data))
	}
	return len(data), err
}

func loadDiskChunk(store *os.Root, decoder *zstd.Decoder, id chunkID, length int, scratch []byte) ([]byte, error) {
	compressed, err := readStoredDiskChunk(store, id)
	if err != nil {
		return nil, err
	}
	return decompressDiskChunk(decoder, compressed, id, length, scratch)
}

func readStoredDiskChunk(store *os.Root, id chunkID) ([]byte, error) {
	name := hex.EncodeToString(id[:])
	shard, err := openChunkDirectory(store, name[:2], false)
	if err != nil {
		return nil, fmt.Errorf("%w: open disk chunk %s: %w", ErrIntegrity, name, err)
	}
	defer shard.Close()
	compressed, err := readMetadata(shard, name, maxStoredChunk)
	if err != nil {
		return nil, fmt.Errorf("%w: read disk chunk %s: %w", ErrIntegrity, name, err)
	}
	return compressed, nil
}

func decompressDiskChunk(decoder *zstd.Decoder, compressed []byte, id chunkID, length int, scratch []byte) ([]byte, error) {
	data, err := decoder.DecodeAll(compressed, scratch[:0:length])
	if err != nil || len(data) != length || sha256.Sum256(data) != id {
		return nil, fmt.Errorf("%w: checksum or size for disk chunk %x", ErrIntegrity, id)
	}
	return data, nil
}

func (p *Point) openDiskIndex(ctx context.Context, name string, virtualBytes uint64) (*os.File, File, error) {
	indexedBytes, indexed := p.Manifest.IndexedDiskCapacity(name)
	if !indexed || virtualBytes != indexedBytes || p.chunks == nil {
		return nil, File{}, ErrIntegrity
	}
	for _, entry := range p.Manifest.Files {
		if entry.Name == name && entry.Bytes == diskIndexSize(virtualBytes) {
			file, err := p.OpenVerified(ctx, entry)
			return file, entry, err
		}
	}
	return nil, File{}, ErrIntegrity
}

func (p *Point) readDiskChunks(ctx context.Context, name string, virtualBytes uint64, consume func(int64, []byte) error) error {
	decoder, err := chunkDecoder()
	if err != nil {
		return err
	}
	defer decoder.Close()
	block := make([]byte, DiskChunkBytes)
	return p.walkDiskIndex(ctx, name, virtualBytes, func(offset int64, length int, id chunkID) error {
		if err := paceTransfer(ctx, length); err != nil {
			return err
		}
		data, err := loadDiskChunk(p.chunks, decoder, id, length, block)
		if err != nil {
			return err
		}
		return consume(offset, data)
	})
}

func (p *Point) walkDiskIndex(ctx context.Context, name string, virtualBytes uint64, visit func(int64, int, chunkID) error) error {
	index, entry, err := p.openDiskIndex(ctx, name, virtualBytes)
	if err != nil {
		return err
	}
	defer index.Close()
	digest := sha256.New()
	if err := walkDiskIndex(ctx, io.TeeReader(index, digest), virtualBytes, visit); err != nil {
		return err
	}
	if hex.EncodeToString(digest.Sum(nil)) != entry.SHA256 {
		return ErrIntegrity
	}
	return nil
}

func (p *Point) walkChunkedIndexes(ctx context.Context, visit func(int64, int, chunkID) error) error {
	for _, entry := range p.Manifest.Files {
		if capacity, indexed := p.Manifest.IndexedDiskCapacity(entry.Name); indexed {
			if err := p.walkDiskIndex(ctx, entry.Name, capacity, visit); err != nil {
				return err
			}
		}
	}
	return nil
}

func walkDiskIndex(ctx context.Context, references io.Reader, virtualBytes uint64, visit func(int64, int, chunkID) error) error {
	for offset := uint64(0); offset < virtualBytes; offset += DiskChunkBytes {
		if err := ctx.Err(); err != nil {
			return err
		}
		var id chunkID
		if _, err := io.ReadFull(references, id[:]); err != nil {
			return errors.Join(ErrIntegrity, err)
		}
		length := int(min(DiskChunkBytes, virtualBytes-offset))
		if err := visit(int64(offset), length, id); err != nil {
			return err
		}
	}
	return nil
}

func (p *Point) transferDiskChunks(ctx context.Context, base map[chunkID]int, receive func(chunkID, int, []byte) error) error {
	decoder, err := chunkDecoder()
	if err != nil {
		return err
	}
	defer decoder.Close()
	buffer := make([]byte, DiskChunkBytes)
	seen := make(map[chunkID]int)
	return p.walkChunkedIndexes(ctx, func(_ int64, length int, id chunkID) error {
		if previousLength, ok := seen[id]; ok {
			if previousLength != length {
				return ErrIntegrity
			}
			return nil
		}
		seen[id] = length
		if base[id] == length {
			return nil
		}
		if err := paceTransfer(ctx, length); err != nil {
			return err
		}
		compressed, err := readStoredDiskChunk(p.chunks, id)
		if err != nil {
			return errors.Join(ErrIntegrity, err)
		}
		if _, err := decompressDiskChunk(decoder, compressed, id, length, buffer); err != nil {
			return err
		}
		return receive(id, length, compressed)
	})
}

func (p *Point) copyDiskChunks(ctx context.Context, stage *Stage) error {
	store, err := openChunkDirectory(stage.repository.root, chunkDirectory, true)
	if err != nil {
		return err
	}
	defer store.Close()
	decoder, err := chunkDecoder()
	if err != nil {
		return err
	}
	defer decoder.Close()
	buffer := make([]byte, DiskChunkBytes)
	return p.transferDiskChunks(ctx, nil, func(id chunkID, length int, compressed []byte) error {
		_, err := stage.storeDiskChunk(store, decoder, id, length, buffer, func() []byte { return compressed })
		return err
	})
}

// RestoreChunkedDisk writes and verifies the entire raw disk on an already
// prepared destination. An interrupted attempt can leave old blocks, so zero
// chunks are written as well. The caller publishes the destination on success.
func (p *Point) RestoreChunkedDisk(ctx context.Context, disk *os.File) error {
	if err := p.readDiskChunks(ctx, DiskIndexName, p.Manifest.VirtualBytes, func(offset int64, data []byte) error {
		_, err := disk.WriteAt(data, offset)
		return err
	}); err != nil {
		return err
	}
	if err := disk.Sync(); err != nil {
		return err
	}
	actual := make([]byte, DiskChunkBytes)
	return p.walkDiskIndex(ctx, DiskIndexName, p.Manifest.VirtualBytes, func(offset int64, length int, id chunkID) error {
		if _, err := disk.ReadAt(actual[:length], offset); err != nil {
			return err
		}
		if sha256.Sum256(actual[:length]) != id {
			return ErrIntegrity
		}
		return nil
	})
}

// MaterializeChunkedDisk reconstructs a checked, sparse raw disk in an
// unnamed file on the chosen filesystem. The caller owns the returned
// read-only descriptor.
func (p *Point) MaterializeChunkedDisk(ctx context.Context, directory string) (*os.File, error) {
	return p.MaterializeDiskIndex(ctx, DiskIndexName, directory)
}

// MaterializeDiskIndex reconstructs the named, manifest-bound disk as sparse raw bytes.
func (p *Point) MaterializeDiskIndex(ctx context.Context, name, directory string) (*os.File, error) {
	capacity, indexed := p.Manifest.IndexedDiskCapacity(name)
	if !indexed {
		return nil, ErrIntegrity
	}
	fd, err := unix.Open(directory, unix.O_TMPFILE|unix.O_RDWR|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, fmt.Errorf("create temporary recovery disk: %w", err)
	}
	disk := os.NewFile(uintptr(fd), "temporary recovery disk")
	defer disk.Close()
	zero := make([]byte, DiskChunkBytes)
	if err := p.readDiskChunks(ctx, name, capacity, func(offset int64, data []byte) error {
		if bytes.Equal(data, zero[:len(data)]) {
			return nil
		}
		_, err := disk.WriteAt(data, offset)
		return err
	}); err != nil {
		return nil, err
	}
	if err := disk.Truncate(int64(capacity)); err != nil {
		return nil, err
	}
	return os.Open(fmt.Sprintf("/proc/self/fd/%d", fd))
}
