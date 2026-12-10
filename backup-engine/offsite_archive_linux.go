package backup

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"filippo.io/age"
)

const offsiteFormatName = "bbhyper-offsite.json"
const offsiteFormat = "{\"format\":\"bbhyper-offsite\",\"version\":1}\n"
const offsiteChunkedFormat = "{\"format\":\"bbhyper-offsite\",\"version\":2}\n"
const offsiteMultiDiskFormat = "{\"format\":\"bbhyper-offsite\",\"version\":3}\n"

func offsiteArchiveFormat(manifest Manifest) string {
	switch manifest.Version {
	case MultiDiskVersion:
		return offsiteMultiDiskFormat
	case ChunkedVersion:
		return offsiteChunkedFormat
	default:
		return offsiteFormat
	}
}

func writeOffsiteArchive(ctx context.Context, output io.Writer, point *Point, encryption ...age.Recipient) error {
	encrypted, err := age.Encrypt(output, encryption...)
	if err != nil {
		return err
	}
	archive := tar.NewWriter(encrypted)
	if err := writeArchiveMetadata(archive, offsiteFormatName, offsiteArchiveFormat(point.Manifest)); err != nil {
		return err
	}
	if err := writeArchivePoint(ctx, archive, point, nil); err != nil {
		return err
	}
	if err := archive.Close(); err != nil {
		return err
	}
	return encrypted.Close()
}

func writeArchiveMetadata(archive *tar.Writer, name, data string) error {
	if err := writeOffsiteHeader(archive, name, int64(len(data))); err != nil {
		return err
	}
	_, err := io.WriteString(archive, data)
	return err
}

func writeArchivePoint(ctx context.Context, archive *tar.Writer, point *Point, base map[chunkID]int) error {
	if err := writeArchiveMetadata(archive, manifestName, string(point.rawManifest)); err != nil {
		return err
	}
	for _, entry := range point.Manifest.Files {
		if err := writeOffsiteHeader(archive, entry.Name, entry.Bytes); err != nil {
			return err
		}
		file, err := point.OpenVerified(ctx, entry)
		if err != nil {
			return err
		}
		count, err := Copy(ctx, archive, io.NewSectionReader(file, 0, entry.Bytes))
		file.Close()
		if err != nil {
			return err
		}
		if count != entry.Bytes {
			return ErrIntegrity
		}
	}
	if point.Manifest.UsesChunkedStorage() {
		return writeArchiveDiskChunks(ctx, archive, point, base)
	}
	return nil
}

func writeOffsiteHeader(archive *tar.Writer, name string, size int64) error {
	return archive.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0600, Size: size})
}

func readOffsiteArchive(ctx context.Context, input io.Reader, pointID, digest string, stage *Stage, identities ...age.Identity) (Manifest, error) {
	plaintext, err := age.Decrypt(contextReader{ctx, input}, identities...)
	if err != nil {
		return Manifest{}, fmt.Errorf("%w: open encrypted backup: %w", ErrIntegrity, err)
	}
	archive := tar.NewReader(plaintext)
	marker, err := readOffsiteMetadata(archive, offsiteFormatName, int64(len(offsiteFormat)))
	if err != nil {
		return Manifest{}, err
	}
	if string(marker) != offsiteFormat && string(marker) != offsiteChunkedFormat && string(marker) != offsiteMultiDiskFormat {
		return Manifest{}, fmt.Errorf("%w: invalid off-site format", ErrIntegrity)
	}
	manifest, raw, err := readArchiveManifest(archive, pointID, digest)
	if err != nil {
		return Manifest{}, err
	}
	if string(marker) != offsiteArchiveFormat(manifest) {
		return Manifest{}, ErrIntegrity
	}
	if err := readArchivePointFiles(ctx, archive, manifest, stage, nil, nil); err != nil {
		return Manifest{}, err
	}
	if _, err := archive.Next(); err != io.EOF {
		return Manifest{}, errors.Join(fmt.Errorf("%w: unexpected archive member", ErrIntegrity), err)
	}
	var tail [1]byte
	if n, err := io.ReadFull(plaintext, tail[:]); n != 0 || err != io.EOF {
		return Manifest{}, errors.Join(fmt.Errorf("%w: invalid encrypted archive ending", ErrIntegrity), err)
	}
	if stage != nil {
		if _, err := stage.sealManifest(raw); err != nil {
			return Manifest{}, err
		}
	}
	return manifest, nil
}

func readArchiveManifest(archive *tar.Reader, pointID, digest string) (Manifest, []byte, error) {
	raw, err := readOffsiteMetadata(archive, manifestName, maxManifest)
	if err != nil {
		return Manifest{}, nil, err
	}
	hash := sha256.Sum256(raw)
	if hex.EncodeToString(hash[:]) != digest {
		return Manifest{}, nil, ErrIntegrity
	}
	manifest, err := decodePointManifest(pointID, raw)
	return manifest, raw, err
}

func readArchivePointFiles(ctx context.Context, archive *tar.Reader, manifest Manifest, stage *Stage, base *Point, baseChunks map[chunkID]int) error {
	var index *os.File
	if manifest.UsesChunkedStorage() {
		var err error
		index, err = openOffsiteDiskIndex()
		if err != nil {
			return err
		}
		defer index.Close()
	}
	hasTPM := false
	var indexCapacities []uint64
	for _, entry := range manifest.Files {
		if stage != nil && !hasTPM && strings.HasPrefix(entry.Name, TPMDirectory+"/") {
			if err := stage.root.Mkdir(TPMDirectory, 0700); err != nil {
				return err
			}
			hasTPM = true
		}
		var extra io.Writer = io.Discard
		if capacity, indexed := manifest.IndexedDiskCapacity(entry.Name); indexed {
			extra = index
			indexCapacities = append(indexCapacities, capacity)
		}
		if err := readOffsiteFile(ctx, archive, stage, entry, extra); err != nil {
			return fmt.Errorf("read archive file %s: %w", entry.Name, err)
		}
	}
	if index != nil {
		if _, err := index.Seek(0, io.SeekStart); err != nil {
			return err
		}
		if err := readArchiveDiskChunks(ctx, archive, index, indexCapacities, stage, base, baseChunks); err != nil {
			return err
		}
	}
	if hasTPM {
		dir, err := stage.root.Open(TPMDirectory)
		if err != nil {
			return err
		}
		return errors.Join(dir.Sync(), dir.Close())
	}
	return nil
}

func readOffsiteMetadata(archive *tar.Reader, name string, maxSize int64) ([]byte, error) {
	header, err := archive.Next()
	if err != nil || header.Typeflag != tar.TypeReg || header.Name != name || header.Size > maxSize {
		return nil, errors.Join(fmt.Errorf("%w: invalid %s", ErrIntegrity, name), err)
	}
	data, err := io.ReadAll(archive)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrIntegrity, err)
	}
	return data, nil
}

func readOffsiteFile(ctx context.Context, archive *tar.Reader, stage *Stage, entry File, extra io.Writer) error {
	header, err := archive.Next()
	if err != nil || header.Typeflag != tar.TypeReg || header.Name != entry.Name || header.Size != entry.Bytes {
		return errors.Join(fmt.Errorf("%w: mismatched file header", ErrIntegrity), err)
	}
	digest := sha256.New()
	writer := io.MultiWriter(digest, extra)
	var file *os.File
	if stage != nil {
		if err := stage.reserveCapacity(uint64(entry.Bytes)); err != nil {
			return err
		}
		file, err = stage.root.OpenFile(entry.Name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		defer file.Close()
		writer = io.MultiWriter(file, writer)
	}
	count, err := Copy(ctx, writer, archive)
	if err != nil {
		return normalizeOffsiteRead(err)
	}
	if count != entry.Bytes || hex.EncodeToString(digest.Sum(nil)) != entry.SHA256 {
		return ErrIntegrity
	}
	if stage == nil {
		return nil
	}
	if err := file.Sync(); err != nil {
		return err
	}
	got, err := stage.Fingerprint(ctx, entry.Name)
	if err != nil {
		return err
	}
	if got != entry {
		return ErrIntegrity
	}
	return nil
}

func normalizeOffsiteRead(err error) error {
	var outputError *os.PathError
	if errors.As(err, &outputError) && outputError.Op == "write" {
		return err
	}
	return fmt.Errorf("%w: %w", ErrIntegrity, err)
}
