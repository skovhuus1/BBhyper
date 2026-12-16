package backup

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

type OffsiteImportReceipt struct {
	PointID        string `json:"pointId"`
	ManifestSHA256 string `json:"manifestSha256"`
	Reused         bool   `json:"reused,omitempty"`
}

// ImportOffsiteArchive validates and publishes a transferred archive without contacting management or a remote repository.
func ImportOffsiteArchive(ctx context.Context, repository *Repository, archivePath, identityPath, pointID, digest string) (OffsiteImportReceipt, error) {
	if !validConfigPath(archivePath) || !ValidID(pointID) || !digestPattern.MatchString(digest) {
		return OffsiteImportReceipt{}, ErrIntegrity
	}
	keys, err := readOffsiteKeys(identityPath)
	if err != nil {
		return OffsiteImportReceipt{}, err
	}
	root, err := os.OpenRoot(filepath.Dir(archivePath))
	if err != nil {
		return OffsiteImportReceipt{}, err
	}
	defer root.Close()
	file, err := root.OpenFile(filepath.Base(archivePath), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return OffsiteImportReceipt{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return OffsiteImportReceipt{}, err
	}
	if !info.Mode().IsRegular() {
		return OffsiteImportReceipt{}, ErrIntegrity
	}
	return importStream(ctx, repository, file, keys, pointID, digest)
}

// ReadArchiveStream authenticates exactly one recovery point from a sequential
// transport. A nil destination verifies the stream without publishing it.
func ReadArchiveStream(ctx context.Context, repository *Repository, input io.Reader, identityPath, pointID, digest string) (OffsiteImportReceipt, error) {
	if input == nil || !ValidID(pointID) || !digestPattern.MatchString(digest) {
		return OffsiteImportReceipt{}, ErrIntegrity
	}
	keys, err := readOffsiteKeys(identityPath)
	if err != nil {
		return OffsiteImportReceipt{}, err
	}
	if repository == nil {
		if _, err := readOffsiteArchive(ctx, input, pointID, digest, nil, keys.identities...); err != nil {
			return OffsiteImportReceipt{}, err
		}
		return OffsiteImportReceipt{PointID: pointID, ManifestSHA256: digest}, nil
	}
	return importStream(ctx, repository, input, keys, pointID, digest)
}

// WriteArchiveStream emits only ciphertext. The media manager must confirm
// durable storage and send back the recorded stream for separate verification.
func WriteArchiveStream(ctx context.Context, repository *Repository, output io.Writer, identityPath, pointID, digest string) error {
	if repository == nil || output == nil || !ValidID(pointID) || !digestPattern.MatchString(digest) {
		return ErrIntegrity
	}
	keys, err := readOffsiteKeys(identityPath)
	if err != nil {
		return err
	}
	point, err := repository.OpenPoint(pointID)
	if err != nil {
		return err
	}
	defer point.Close()
	if point.SHA256 != digest {
		return ErrIntegrity
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return writeOffsiteArchive(ctx, output, point, keys.recipients()...)
}

func importStream(ctx context.Context, repository *Repository, file io.Reader, keys offsiteKeys, pointID, digest string) (OffsiteImportReceipt, error) {
	stage, err := repository.BeginWithContext(ctx, pointID)
	reused := errors.Is(err, os.ErrExist)
	if err != nil && !reused {
		return OffsiteImportReceipt{}, err
	}
	if stage != nil {
		defer stage.Close()
	}
	if _, err := readOffsiteArchive(ctx, file, pointID, digest, stage, keys.identities...); err != nil {
		return OffsiteImportReceipt{}, err
	}
	if reused {
		point, err := repository.OpenPoint(pointID)
		if err != nil {
			return OffsiteImportReceipt{}, err
		}
		defer point.Close()
		if point.SHA256 != digest {
			return OffsiteImportReceipt{}, ErrIntegrity
		}
		if err := point.Verify(ctx); err != nil {
			return OffsiteImportReceipt{}, err
		}
	} else {
		if err := ctx.Err(); err != nil {
			return OffsiteImportReceipt{}, err
		}
		if err := stage.Publish(); err != nil {
			return OffsiteImportReceipt{}, err
		}
	}
	return OffsiteImportReceipt{PointID: pointID, ManifestSHA256: digest, Reused: reused}, nil
}
