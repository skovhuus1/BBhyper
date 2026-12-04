package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"filippo.io/age"
)

type offsiteRepository interface {
	close()
	checkMarker(create bool) error
	checkDestination() error
	publish(name, manifest string, maximumBytes uint64, write func(io.Writer) error, verify func(string) error) error
	readPoint(name string, input VerificationRequest, stage *Stage) (Manifest, error)
	recipients() []age.Recipient
}

func checkRepositoryIDAvailable(root *os.Root, id, ownSuffix string) error {
	for _, suffix := range []string{".json", sftpProfileSuffix, mountedNFS.suffix(), mountedSMB.suffix(), s3ProfileSuffix, webDAVProfileSuffix, ftpsProfileSuffix, rsyncProfileSuffix, tapeProfileSuffix} {
		if suffix == ownSuffix {
			continue
		}
		if _, err := root.Lstat(id + suffix); !errors.Is(err, os.ErrNotExist) {
			if err == nil {
				return ErrManagedRepository
			}
			return err
		}
	}
	return nil
}

func IsManagedOffsiteRepository(id string) bool {
	if !ValidID(id) {
		return false
	}
	root, err := os.OpenRoot(ManagedRepositoriesDir)
	if err != nil {
		return false
	}
	defer root.Close()
	if _, err := loadSFTPProfile(root, id); err == nil {
		return true
	}
	if _, err := loadS3Profile(root, id); err == nil {
		return true
	}
	if _, err := loadWebDAVProfile(root, id); err == nil {
		return true
	}
	if _, err := loadFTPSProfile(root, id); err == nil {
		return true
	}
	if _, err := loadRsyncProfile(root, id); err == nil {
		return true
	}
	if _, err := loadTapeProfile(root, id); err == nil {
		return true
	}
	for _, kind := range mountedRepositoryKinds {
		if _, err := loadMountedProfile(root, id, kind); err == nil {
			return true
		}
	}
	return false
}

func openManagedOffsiteRepository(ctx context.Context, root *os.Root, id string, allowReadOnly bool) (offsiteRepository, error) {
	sftp, err := loadSFTPProfile(root, id)
	if !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return nil, err
		}
		return connectSFTPRepository(ctx, sftp)
	}
	s3, err := loadS3Profile(root, id)
	if !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return nil, err
		}
		return connectS3Repository(ctx, s3)
	}
	webDAV, err := loadWebDAVProfile(root, id)
	if !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return nil, err
		}
		return connectWebDAVRepository(ctx, webDAV)
	}
	ftps, err := loadFTPSProfile(root, id)
	if !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return nil, err
		}
		return connectFTPSRepository(ctx, ftps)
	}
	rsync, err := loadRsyncProfile(root, id)
	if !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return nil, err
		}
		return connectRsyncRepository(ctx, rsync)
	}
	tape, err := loadTapeProfile(root, id)
	if !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return nil, err
		}
		return connectTapeRepository(ctx, tape)
	}
	for _, kind := range mountedRepositoryKinds {
		profile, err := loadMountedProfile(root, id, kind)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return openMountedRepository(ctx, profile, allowReadOnly)
	}
	return nil, os.ErrNotExist
}

func offsiteObjectName(pointID string) string { return pointID + ".bbh.age" }

func copyPointOffsite(ctx context.Context, registry *Repository, remote offsiteRepository, input CopyRequest) (CopyReceipt, error) {
	if err := remote.checkMarker(false); err != nil {
		return CopyReceipt{}, err
	}
	name := offsiteObjectName(input.PointID)
	reused, err := remote.readPoint(name, input.VerificationRequest, nil)
	if err == nil {
		return offsiteCopyReceipt(remote, input, reused, true), nil
	}
	if !errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrIntegrity) {
		return CopyReceipt{}, err
	}
	if err := remote.checkDestination(); err != nil {
		return CopyReceipt{}, err
	}

	repository, err := openManagedRepository(registry.root, input.RepositoryID)
	if err != nil {
		return CopyReceipt{}, err
	}
	defer repository.Close()
	point, err := repository.OpenPoint(input.PointID)
	if err != nil {
		return CopyReceipt{}, err
	}
	defer point.Close()
	if point.SHA256 != input.ManifestSHA256 {
		return CopyReceipt{}, ErrIntegrity
	}
	err = remote.publish(name, input.ManifestSHA256, offsiteArchiveSizeBound(point.Manifest), func(output io.Writer) error {
		return writeOffsiteArchive(ctx, output, point, remote.recipients()...)
	}, func(staging string) error {
		_, err := remote.readPoint(staging, input.VerificationRequest, nil)
		return err
	})
	if errors.Is(err, os.ErrExist) {
		manifest, err := remote.readPoint(name, input.VerificationRequest, nil)
		if err != nil {
			return CopyReceipt{}, err
		}
		return offsiteCopyReceipt(remote, input, manifest, true), nil
	}
	if err != nil {
		return CopyReceipt{}, err
	}
	return offsiteCopyReceipt(remote, input, point.Manifest, false), nil
}

func offsiteCopyReceipt(remote offsiteRepository, input CopyRequest, manifest Manifest, reused bool) CopyReceipt {
	receipt := pointCopyReceipt(input, manifest, reused)
	if s3, ok := remote.(*s3Repository); ok {
		receipt.ProtectedUntil = s3.protectedUntil
	}
	return receipt
}

func fetchPointIntoStage(ctx context.Context, remote offsiteRepository, stage *Stage, input CopyRequest) (CopyReceipt, error) {
	manifest, err := publishOffsitePoint(ctx, remote, stage, input.VerificationRequest)
	if err != nil {
		return CopyReceipt{}, err
	}
	return pointCopyReceipt(input, manifest, false), nil
}

// DownloadManagedOffsitePoint stages the verified point in the caller's private repository.
func DownloadManagedOffsitePoint(ctx context.Context, input VerificationRequest, destination *Repository) error {
	if !input.Valid() {
		return ErrIntegrity
	}
	registry, err := openDirectory(ManagedRepositoriesDir)
	if err != nil {
		return err
	}
	defer registry.Close()
	stage, err := destination.BeginWithContext(ctx, input.PointID)
	if errors.Is(err, os.ErrExist) {
		ready, err := destination.OpenPoint(input.PointID)
		if err != nil {
			return err
		}
		defer ready.Close()
		if ready.SHA256 != input.ManifestSHA256 {
			return ErrIntegrity
		}
		return ready.Verify(ctx)
	}
	if err != nil {
		return err
	}
	defer stage.Close()
	remote, err := openManagedOffsiteRepository(ctx, registry.root, input.RepositoryID, false)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrManagedRepository, err)
	}
	defer remote.close()
	_, err = publishOffsitePoint(ctx, remote, stage, input)
	return err
}

func publishOffsitePoint(ctx context.Context, remote offsiteRepository, stage *Stage, input VerificationRequest) (Manifest, error) {
	manifest, err := readVerifiedOffsitePoint(ctx, remote, stage, input)
	if err != nil {
		return Manifest{}, err
	}
	if err := stage.Publish(); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

func readVerifiedOffsitePoint(ctx context.Context, remote offsiteRepository, stage *Stage, input VerificationRequest) (Manifest, error) {
	if err := remote.checkMarker(false); err != nil {
		return Manifest{}, err
	}
	manifest, err := remote.readPoint(offsiteObjectName(input.PointID), input, stage)
	if err != nil {
		return Manifest{}, err
	}
	if err := ctx.Err(); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}
