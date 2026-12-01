package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The signed manifest always describes the one complete image. This fixed
// layout determines the part order and lengths without changing its schema.
const (
	isoPartSize = 1 << 30
	maxISOParts = 995 // GitHub allows 1000 assets and the release has five other files.
)

func imageParts(size int64) ([]Asset, error) {
	count := (size-1)/isoPartSize + 1
	if size <= 0 || count > maxISOParts {
		return nil, errors.New("ISO size exceeds the supported GitHub part layout")
	}
	parts := make([]Asset, 0, count)
	for offset, index := int64(0), 1; offset < size; index++ {
		partSize := min(int64(isoPartSize), size-offset)
		parts = append(parts, Asset{Name: fmt.Sprintf("%s.part%04d", Image, index), Size: partSize})
		offset += partSize
	}
	return parts, nil
}

// SplitISO writes a verified part set for the image described by the manifest.
// The destination directory appears only after every part has been written.
func (m Manifest) SplitISO(ctx context.Context, source *os.Root, output string) error {
	if err := m.validate(); err != nil {
		return err
	}
	image := m.Artifacts[0]
	parts, err := imageParts(image.Size)
	if err != nil {
		return err
	}
	in, err := openExactISO(source, image)
	if err != nil {
		return err
	}
	defer in.Close()
	digest := sha256.New()
	reader := contextReader{ctx: ctx, reader: in}
	return publishImageDirectory(ctx, output, func(staging *os.Root) error {
		for _, part := range parts {
			section := &io.LimitedReader{R: io.TeeReader(reader, digest), N: part.Size}
			if err := writeSyncedFile(staging, part.Name, section); err != nil {
				return err
			}
			if section.N != 0 {
				return fmt.Errorf("%s ended before the signed image size", Image)
			}
		}
		if err := checkISOEnd(reader, Image); err != nil {
			return err
		}
		return checkISOHash(image, digest)
	})
}

// AssembleISO publishes one verified image from a full file or its parts.
// A user can retry with an existing valid output, including after a rename.
func (m Manifest) AssembleISO(ctx context.Context, source *os.Root, output string) error {
	if err := m.validate(); err != nil {
		return err
	}
	image := m.Artifacts[0]
	return materializeISO(ctx, output, image, func(out io.Writer) error {
		return copyISOSource(ctx, source, image, out)
	})
}

func materializeISO(ctx context.Context, output string, image Asset, copyImage func(io.Writer) error) error {
	if info, err := os.Lstat(output); err == nil {
		if !info.IsDir() {
			return errors.New("ISO destination is not a directory")
		}
		existing, err := os.OpenRoot(output)
		if err != nil {
			return err
		}
		defer existing.Close()
		return verifyExistingISO(ctx, existing, image)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return publishImageDirectory(ctx, output, func(staging *os.Root) error {
		out, err := staging.OpenFile(Image, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		digest := sha256.New()
		if err := copyImage(io.MultiWriter(out, digest)); err != nil {
			return errors.Join(err, out.Close())
		}
		if err := checkISOHash(image, digest); err != nil {
			return errors.Join(err, out.Close())
		}
		return errors.Join(out.Sync(), out.Close())
	})
}

func copyISOSource(ctx context.Context, source *os.Root, image Asset, out io.Writer) error {
	if _, err := source.Lstat(Image); err == nil {
		return copyISOFile(ctx, source, image, out)
	} else if errors.Is(err, os.ErrNotExist) {
		parts, err := imageParts(image.Size)
		if err != nil {
			return err
		}
		if err := checkISOPartNames(source, parts); err != nil {
			return err
		}
		for _, part := range parts {
			if err := copyISOFile(ctx, source, part, out); err != nil {
				return err
			}
		}
	} else {
		return err
	}
	return nil
}

func checkISOPartNames(source *os.Root, parts []Asset) error {
	entries, err := fs.ReadDir(source.FS(), ".")
	if err != nil {
		return err
	}
	expected := make(map[string]bool, len(parts))
	for _, part := range parts {
		expected[part.Name] = true
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, Image+".part") {
			if !expected[name] {
				return fmt.Errorf("unexpected ISO part %s", name)
			}
			delete(expected, name)
		}
	}
	for _, part := range parts {
		if expected[part.Name] {
			return fmt.Errorf("missing ISO part %s", part.Name)
		}
	}
	return nil
}

func verifyExistingISO(ctx context.Context, directory *os.Root, image Asset) error {
	digest := sha256.New()
	if err := copyISOFile(ctx, directory, image, digest); err != nil {
		return err
	}
	return checkISOHash(image, digest)
}

func openExactISO(source *os.Root, asset Asset) (*os.File, error) {
	file, info, err := openRegular(source, asset.Name)
	if err != nil {
		return nil, err
	}
	if info.Size() != asset.Size {
		file.Close()
		return nil, fmt.Errorf("%s does not have the expected size", asset.Name)
	}
	return file, nil
}

func copyISOFile(ctx context.Context, source *os.Root, asset Asset, out io.Writer) error {
	in, err := openExactISO(source, asset)
	if err != nil {
		return err
	}
	defer in.Close()
	return copyISOStream(out, contextReader{ctx: ctx, reader: in}, asset)
}

func copyISOStream(out io.Writer, reader io.Reader, asset Asset) error {
	if _, err := io.CopyN(out, reader, asset.Size); err != nil {
		return fmt.Errorf("copy %s: %w", asset.Name, err)
	}
	return checkISOEnd(reader, asset.Name)
}

func checkISOEnd(reader io.Reader, name string) error {
	var extra [1]byte
	_, err := io.ReadFull(reader, extra[:])
	switch err {
	case io.EOF:
		return nil
	case nil:
		return fmt.Errorf("%s exceeds the expected size", name)
	default:
		return err
	}
}

func checkISOHash(image Asset, digest hash.Hash) error {
	if hex.EncodeToString(digest.Sum(nil)) != image.SHA256 {
		return fmt.Errorf("%s differs from the signed manifest", image.Name)
	}
	return nil
}

func publishImageDirectory(ctx context.Context, output string, prepare func(*os.Root) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := os.Lstat(output); err == nil {
		return errors.New("the image destination already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(output)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	temp, err := os.MkdirTemp(parent, ".bbhyper-iso-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	staging, err := os.OpenRoot(temp)
	if err != nil {
		return err
	}
	err = prepare(staging)
	if err == nil {
		err = syncDirectory(staging)
	}
	if err := errors.Join(err, staging.Close()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(temp, output); err != nil {
		return err
	}
	parentRoot, err := os.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer parentRoot.Close()
	return syncDirectory(parentRoot)
}
