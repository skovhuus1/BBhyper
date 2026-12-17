package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func CopyManagedPoint(ctx context.Context, input CopyRequest) (CopyReceipt, error) {
	if !input.Valid() {
		return CopyReceipt{}, ErrIntegrity
	}
	ctx, release, err := WithRepositoryLimits(ctx, input.RepositoryID, input.DestinationRepositoryID)
	if err != nil {
		return CopyReceipt{}, err
	}
	defer release()
	return copyManagedPoint(ctx, ManagedRepositoriesDir, input)
}

func copyManagedPoint(ctx context.Context, config string, input CopyRequest) (CopyReceipt, error) {
	if !input.Valid() {
		return CopyReceipt{}, ErrIntegrity
	}
	registry, err := openDirectory(config)
	if err != nil {
		return CopyReceipt{}, err
	}
	defer registry.Close()
	destination, err := openManagedRepository(registry.root, input.DestinationRepositoryID)
	if errors.Is(err, os.ErrNotExist) && !errors.Is(err, ErrManagedRepository) {
		remote, err := openManagedOffsiteRepository(ctx, registry.root, input.DestinationRepositoryID, false)
		if err != nil {
			return CopyReceipt{}, fmt.Errorf("%w: %w", ErrManagedRepository, err)
		}
		defer remote.close()
		return copyPointOffsite(ctx, registry, remote, input)
	}
	if err != nil {
		return CopyReceipt{}, err
	}
	defer destination.Close()
	stage, err := destination.BeginWithContext(ctx, input.PointID)
	if errors.Is(err, os.ErrExist) {
		return reusePointCopy(ctx, destination, input)
	}
	if err != nil {
		return CopyReceipt{}, err
	}
	defer stage.Close()
	source, err := openManagedRepository(registry.root, input.RepositoryID)
	if errors.Is(err, os.ErrNotExist) && !errors.Is(err, ErrManagedRepository) {
		remote, err := openManagedOffsiteRepository(ctx, registry.root, input.RepositoryID, false)
		if err != nil {
			return CopyReceipt{}, fmt.Errorf("%w: %w", ErrManagedRepository, err)
		}
		defer remote.close()
		return fetchPointIntoStage(ctx, remote, stage, input)
	}
	if err != nil {
		return CopyReceipt{}, err
	}
	defer source.Close()
	point, err := source.OpenPoint(input.PointID)
	if err != nil {
		return CopyReceipt{}, err
	}
	defer point.Close()
	if point.SHA256 != input.ManifestSHA256 {
		return CopyReceipt{}, ErrIntegrity
	}
	hasTPM := false
	for _, entry := range point.Manifest.Files {
		if !hasTPM && strings.HasPrefix(entry.Name, TPMDirectory+"/") {
			if err := stage.root.Mkdir(TPMDirectory, 0700); err != nil {
				return CopyReceipt{}, err
			}
			hasTPM = true
		}
		if err := copyPointFile(ctx, stage, point, entry); err != nil {
			return CopyReceipt{}, fmt.Errorf("copy backup file %s: %w", entry.Name, err)
		}
	}
	if hasTPM {
		dir, err := stage.root.Open(TPMDirectory)
		if err != nil {
			return CopyReceipt{}, err
		}
		err = dir.Sync()
		dir.Close()
		if err != nil {
			return CopyReceipt{}, err
		}
	}
	if point.Manifest.UsesChunkedStorage() {
		if err := point.copyDiskChunks(ctx, stage); err != nil {
			return CopyReceipt{}, err
		}
	}
	digest, err := stage.sealManifest(point.rawManifest)
	if err != nil {
		return CopyReceipt{}, err
	}
	if digest != input.ManifestSHA256 {
		return CopyReceipt{}, ErrIntegrity
	}
	if err := ctx.Err(); err != nil {
		return CopyReceipt{}, err
	}
	if err := stage.Publish(); err != nil {
		return CopyReceipt{}, err
	}
	return pointCopyReceipt(input, point.Manifest, false), nil
}

func copyPointFile(ctx context.Context, stage *Stage, point *Point, entry File) error {
	source, err := point.root.OpenFile(entry.Name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrIntegrity, err)
	}
	defer source.Close()
	before, err := privateStat(source, unix.S_IFREG)
	if err != nil || before.Size != entry.Bytes {
		return ErrIntegrity
	}
	if err := stage.reserveCapacity(uint64(entry.Bytes)); err != nil {
		return err
	}
	destination, err := stage.root.OpenFile(entry.Name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer destination.Close()
	n, err := Copy(ctx, destination, io.NewSectionReader(source, 0, entry.Bytes))
	if err != nil {
		return err
	}
	after, err := privateStat(source, unix.S_IFREG)
	if err != nil || n != before.Size || after.Size != before.Size || after.Mtim != before.Mtim || after.Ctim != before.Ctim {
		return ErrIntegrity
	}
	if err := destination.Sync(); err != nil {
		return err
	}
	actual, err := stage.Fingerprint(ctx, entry.Name)
	if err != nil {
		return err
	}
	if actual != entry {
		return ErrIntegrity
	}
	return nil
}

func reusePointCopy(ctx context.Context, destination *Repository, input CopyRequest) (CopyReceipt, error) {
	point, err := destination.OpenPoint(input.PointID)
	if err != nil {
		return CopyReceipt{}, err
	}
	defer point.Close()
	if point.SHA256 != input.ManifestSHA256 {
		return CopyReceipt{}, os.ErrExist
	}
	if err := point.Verify(ctx); err != nil {
		return CopyReceipt{}, err
	}
	if err := destination.dir.Sync(); err != nil {
		return CopyReceipt{}, err
	}
	return pointCopyReceipt(input, point.Manifest, true), nil
}

func pointCopyReceipt(input CopyRequest, manifest Manifest, reused bool) CopyReceipt {
	return CopyReceipt{CopyRequest: input, CopiedAt: time.Now().UTC(), Files: len(manifest.Files), StoredBytes: manifest.StoredBytes(), Reused: reused}
}
