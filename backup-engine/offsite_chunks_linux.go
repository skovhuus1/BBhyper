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

func writeOffsiteDiskChunks(ctx context.Context, archive *tar.Writer, point *Point) error {
	return point.transferDiskChunks(ctx, func(id chunkID, _ int, compressed []byte) error {
		if err := writeOffsiteHeader(archive, diskChunkArchiveName(id), int64(len(compressed))); err != nil {
			return err
		}
		_, err := archive.Write(compressed)
		return err
	})
}

func readOffsiteDiskChunks(ctx context.Context, archive *tar.Reader, index io.Reader, virtualBytes uint64, stage *Stage) error {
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
	return walkDiskIndex(ctx, index, virtualBytes, func(_ int64, length int, id chunkID) error {
		if previousLength, ok := seen[id]; ok {
			if previousLength != length {
				return ErrIntegrity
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
		seen[id] = length
		return nil
	})
}
