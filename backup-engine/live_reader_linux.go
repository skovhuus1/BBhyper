package backup

import (
	"context"
	"io"
	"sync"
)

// WithDiskReader pins a verified index in memory. Payloads are verified
// on demand. The caller must finish all reads before returning.
func (p *Point) WithDiskReader(ctx context.Context, diskID string, use func(io.ReaderAt, uint64) error) error {
	entry, size, err := p.Manifest.DiskFile(diskID)
	if err != nil {
		return err
	}
	var refs []chunkID
	if err = p.walkDiskIndex(ctx, entry.Name, size, func(_ int64, _ int, id chunkID) error {
		refs = append(refs, id)
		return nil
	}); err != nil {
		return err
	}
	decoder, err := chunkDecoder()
	if err != nil {
		return err
	}
	defer decoder.Close()
	var mu sync.Mutex
	block := make([]byte, DiskChunkBytes)
	var cached []byte
	var last chunkID
	read := func(dst []byte, off int64) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		if off < 0 {
			return 0, ErrIntegrity
		}
		n := 0
		for len(dst) > 0 {
			if err := ctx.Err(); err != nil {
				return n, err
			}
			pos := uint64(off)
			if pos >= size {
				return n, io.EOF
			}
			index := pos / DiskChunkBytes
			length := int(min(size-index*DiskChunkBytes, DiskChunkBytes))
			id := refs[index]
			if cached == nil || last != id || len(cached) != length {
				cached = nil
				data, err := loadDiskChunk(p.chunks, decoder, id, length, block)
				if err != nil {
					return n, err
				}
				cached, last = data, id
			}
			count := copy(dst, cached[pos%DiskChunkBytes:])
			dst = dst[count:]
			off += int64(count)
			n += count
		}
		return n, nil
	}
	return use(liveReader(read), size)
}

type liveReader func([]byte, int64) (int, error)

func (f liveReader) ReadAt(buf []byte, off int64) (int, error) { return f(buf, off) }
