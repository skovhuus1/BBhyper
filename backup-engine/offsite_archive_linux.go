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

func writeOffsiteArchive(ctx context.Context, output io.Writer, point *Point, encryption age.Recipient) error {
	encrypted, err := age.Encrypt(output, encryption)
	if err != nil {
		return err
	}
	archive := tar.NewWriter(encrypted)
	for _, entry := range []struct{ name, data string }{
		{offsiteFormatName, offsiteFormat}, {manifestName, string(point.rawManifest)},
	} {
		if err := writeOffsiteHeader(archive, entry.name, int64(len(entry.data))); err != nil {
			return err
		}
		if _, err := io.WriteString(archive, entry.data); err != nil {
			return err
		}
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
	if err := archive.Close(); err != nil {
		return err
	}
	return encrypted.Close()
}

func writeOffsiteHeader(archive *tar.Writer, name string, size int64) error {
	return archive.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0600, Size: size})
}

func readOffsiteArchive(ctx context.Context, input io.Reader, identity age.Identity, pointID, digest string, stage *Stage) (Manifest, error) {
	plaintext, err := age.Decrypt(contextReader{ctx, input}, identity)
	if err != nil {
		return Manifest{}, fmt.Errorf("%w: open encrypted backup: %w", ErrIntegrity, err)
	}
	archive := tar.NewReader(plaintext)
	marker, err := readOffsiteMetadata(archive, offsiteFormatName, int64(len(offsiteFormat)))
	if err != nil {
		return Manifest{}, err
	}
	if string(marker) != offsiteFormat {
		return Manifest{}, fmt.Errorf("%w: invalid off-site format", ErrIntegrity)
	}
	raw, err := readOffsiteMetadata(archive, manifestName, maxManifest)
	if err != nil {
		return Manifest{}, err
	}
	hash := sha256.Sum256(raw)
	if hex.EncodeToString(hash[:]) != digest {
		return Manifest{}, ErrIntegrity
	}
	manifest, err := decodePointManifest(pointID, raw)
	if err != nil {
		return Manifest{}, err
	}
	hasTPM := false
	for _, entry := range manifest.Files {
		if stage != nil && !hasTPM && strings.HasPrefix(entry.Name, TPMDirectory+"/") {
			if err := stage.root.Mkdir(TPMDirectory, 0700); err != nil {
				return Manifest{}, err
			}
			hasTPM = true
		}
		if err := readOffsiteFile(ctx, archive, stage, entry); err != nil {
			return Manifest{}, fmt.Errorf("read encrypted backup file %s: %w", entry.Name, err)
		}
	}
	if _, err := archive.Next(); err != io.EOF {
		return Manifest{}, errors.Join(fmt.Errorf("%w: unexpected archive member", ErrIntegrity), err)
	}
	var tail [1]byte
	if n, err := io.ReadFull(plaintext, tail[:]); n != 0 || err != io.EOF {
		return Manifest{}, errors.Join(fmt.Errorf("%w: invalid encrypted archive ending", ErrIntegrity), err)
	}
	if stage != nil {
		if hasTPM {
			dir, err := stage.root.Open(TPMDirectory)
			if err != nil {
				return Manifest{}, err
			}
			err = errors.Join(dir.Sync(), dir.Close())
			if err != nil {
				return Manifest{}, err
			}
		}
		if _, err := stage.sealManifest(raw); err != nil {
			return Manifest{}, err
		}
	}
	return manifest, nil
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

func readOffsiteFile(ctx context.Context, archive *tar.Reader, stage *Stage, entry File) error {
	header, err := archive.Next()
	if err != nil || header.Typeflag != tar.TypeReg || header.Name != entry.Name || header.Size != entry.Bytes {
		return errors.Join(fmt.Errorf("%w: mismatched file header", ErrIntegrity), err)
	}
	digest := sha256.New()
	var writer io.Writer = digest
	var file *os.File
	if stage != nil {
		file, err = stage.root.OpenFile(entry.Name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		defer file.Close()
		writer = io.MultiWriter(file, digest)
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
