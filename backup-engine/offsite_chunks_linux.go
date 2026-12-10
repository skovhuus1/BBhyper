package backup

import (
	"archive/tar"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

func openOffsiteDiskIndex() (*os.File, error) {
	directory := os.Getenv("BBHYPER_OFFSITE_INDEX_DIR")
	if directory == "" {
		directory = os.TempDir()
	}
	fd, err := unix.Open(directory, unix.O_TMPFILE|unix.O_RDWR|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), "off-site backup index"), nil
}

func diskChunkArchiveName(id chunkID) string {
	return "chunks/" + hex.EncodeToString(id[:])
}

func writeArchiveDiskChunks(ctx context.Context, archive *tar.Writer, point *Point, base map[chunkID]int) error {
	return point.transferDiskChunks(ctx, base, func(id chunkID, _ int, compressed []byte) error {
		if err := writeOffsiteHeader(archive, diskChunkArchiveName(id), int64(len(compressed))); err != nil {
			return err
		}
		_, err := archive.Write(compressed)
		return err
	})
}

func readArchiveDiskChunks(ctx context.Context, archive *tar.Reader, index io.Reader, capacities []uint64, stage *Stage, base *Point, baseChunks map[chunkID]int) error {
	var store *os.Root
	if stage != nil {
		var err error
		store, err = openChunkDirectory(stage.repository.root, chunkDirectory, true)
		if err != nil {
			return err
		}
		defer store.Close()
	}
	decoder, err := chunkDecoder()
	if err != nil {
		return err
	}
	defer decoder.Close()
	buffer := make([]byte, DiskChunkBytes)
	seen := make(map[chunkID]int)
	receive := func(_ int64, length int, id chunkID) error {
		if previousLength, ok := seen[id]; ok {
			if previousLength != length {
				return ErrIntegrity
			}
			return nil
		}
		seen[id] = length
		if baseChunks[id] == length {
			// A referenced base block must still be readable and correct at the
			// destination, even when the expected manifest is already present.
			if _, err := loadDiskChunk(base.chunks, decoder, id, length, buffer); err != nil {
				return errors.Join(ErrIntegrity, err)
			}
			return nil
		}
		header, err := archive.Next()
		if err != nil || header.Typeflag != tar.TypeReg || header.Name != diskChunkArchiveName(id) ||
			header.Size <= 0 || header.Size > maxStoredChunk {
			return errors.Join(ErrIntegrity, err)
		}
		compressed, err := io.ReadAll(archive)
		if err != nil || int64(len(compressed)) != header.Size {
			return errors.Join(ErrIntegrity, err)
		}
		if _, err := decompressDiskChunk(decoder, compressed, id, length, buffer); err != nil {
			return err
		}
		if store != nil {
			if _, err := stage.storeDiskChunk(store, decoder, id, length, buffer, func() []byte { return compressed }); err != nil {
				return err
			}
		}
		return nil
	}
	for _, bytes := range capacities {
		if err := walkDiskIndex(ctx, index, bytes, receive); err != nil {
			return err
		}
	}
	return nil
}
