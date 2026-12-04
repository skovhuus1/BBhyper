package backup

import (
	"context"
	"errors"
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
