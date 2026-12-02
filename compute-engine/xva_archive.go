package compute

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/cespare/xxhash/v2"
	"github.com/klauspost/compress/zstd"
)

const (
	xvaChunkSize   = 1 << 20
	maxXVAMetadata = 4 << 20
	maxXVAPadding  = 64 << 10
)

type xvaArchive struct {
	reader io.Reader
	tar    *tar.Reader
	first  *tar.Header
	close  func()
	plan   xvaPlan
}

func openXVAArchive(ctx context.Context, input io.Reader) (_ *xvaArchive, err error) {
	raw := bufio.NewReader(&importContextReader{ctx: ctx, reader: input})
	magic, err := raw.Peek(4)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrImportPackage, err)
	}
	var reader io.Reader = raw
	closeArchive := func() {}
	switch {
	case magic[0] == 0x1f && magic[1] == 0x8b:
		decoder, err := gzip.NewReader(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrImportPackage, err)
		}
		reader = decoder
		closeArchive = func() { _ = decoder.Close() }
	case bytes.Equal(magic, []byte{0x28, 0xb5, 0x2f, 0xfd}):
		decoder, err := zstd.NewReader(raw, zstd.WithDecoderConcurrency(1),
			zstd.WithDecoderMaxWindow(64<<20), zstd.WithDecoderMaxMemory(128<<20))
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrImportPackage, err)
		}
		reader, closeArchive = decoder, decoder.Close
	}
	defer func() {
		if err != nil {
			closeArchive()
		}
	}()
	stream := tar.NewReader(reader)
	header, err := stream.Next()
	if err != nil || header.Typeflag != tar.TypeReg || header.Name != "ova.xml" ||
		header.Size <= 0 || header.Size > maxXVAMetadata {
		return nil, fmt.Errorf("%w: XVA metadata is absent or too large", ErrImportPackage)
	}
	metadata, err := io.ReadAll(stream)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrImportPackage, err)
	}
	plan, err := readXVAMetadata(metadata)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrImportPackage, err)
	}
	first, err := stream.Next()
	if err != nil || first.Typeflag != tar.TypeReg || first.Name != plan.disk+"/00000000" ||
		first.Size != min(xvaChunkSize, int64(plan.capacity)) {
		return nil, fmt.Errorf("%w: XVA is missing its first disk block", ErrImportPackage)
	}
	return &xvaArchive{reader: reader, tar: stream, first: first, close: closeArchive, plan: plan}, nil
}

func (archive *xvaArchive) extract(ctx context.Context, target io.WriterAt) error {
	block := make([]byte, xvaChunkSize)
	zeros := make([]byte, xvaChunkSize)
	capacity := int64(archive.plan.capacity)
	var end, keepalives int64
	previous := int64(-1)
	header := archive.first
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		name, found := strings.CutPrefix(header.Name, archive.plan.disk+"/")
		number, err := strconv.ParseUint(name, 10, 32)
		index := int64(number)
		if !found || len(name) != 8 || err != nil || index <= previous || header.Typeflag != tar.TypeReg {
			return fmt.Errorf("%w: unexpected XVA disk entry %q", ErrImportPackage, header.Name)
		}
		// XAPI gives empty keepalive entries a sequence number but no disk bytes.
		offset := (index - keepalives) * xvaChunkSize
		if offset < end || offset >= capacity || (header.Size == 0 && capacity-offset <= xvaChunkSize) ||
			(header.Size != 0 && header.Size != min(xvaChunkSize, capacity-offset)) {
			return fmt.Errorf("%w: invalid size or offset for XVA block %s", ErrImportPackage, name)
		}
		data := block[:header.Size]
		if _, err := io.ReadFull(archive.tar, data); err != nil {
			return fmt.Errorf("%w: %w", ErrImportPackage, err)
		}
		if err := archive.verifyChecksum(header.Name, data); err != nil {
			return err
		}
		if len(data) == 0 {
			keepalives++
		} else {
			end = offset + int64(len(data))
			if !bytes.Equal(data, zeros[:len(data)]) {
				if _, err := target.WriteAt(data, offset); err != nil {
					return err
				}
			}
		}
		previous = index
		header, err = archive.tar.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("%w: %w", ErrImportPackage, err)
		}
	}
	if end != capacity {
		return fmt.Errorf("%w: XVA is missing its last disk block", ErrImportPackage)
	}
	// Complete decompression so a damaged gzip or zstd trailer cannot be ignored.
	padding, err := io.ReadAll(io.LimitReader(archive.reader, maxXVAPadding+1))
	if err != nil || len(padding) > maxXVAPadding || len(bytes.Trim(padding, "\x00")) != 0 {
		return fmt.Errorf("%w: invalid XVA trailer", ErrImportPackage)
	}
	return nil
}

func (archive *xvaArchive) verifyChecksum(block string, data []byte) error {
	header, err := archive.tar.Next()
	if err != nil || header.Typeflag != tar.TypeReg || header.Size <= 0 || header.Size > 64 {
		return fmt.Errorf("%w: missing XVA checksum for %s", ErrImportChecksum, block)
	}
	var expected string
	switch strings.ToLower(header.Name) {
	case strings.ToLower(block) + ".xxhash":
		expected = fmt.Sprintf("%016x", xxhash.Sum64(data))
	case strings.ToLower(block) + ".checksum":
		expected = fmt.Sprintf("%x", sha1.Sum(data))
	default:
		return fmt.Errorf("%w: unexpected XVA checksum for %s", ErrImportChecksum, block)
	}
	checksum, err := io.ReadAll(archive.tar)
	if err != nil || !strings.EqualFold(strings.TrimSpace(string(checksum)), expected) {
		return fmt.Errorf("%w: XVA block %s", ErrImportChecksum, block)
	}
	return nil
}
