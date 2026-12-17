package backup

import (
	"context"
	"errors"
	"time"
)

func VerifyManagedPoint(ctx context.Context, input VerificationRequest) (VerificationReceipt, error) {
	if !input.Valid() {
		return VerificationReceipt{}, ErrIntegrity
	}
	ctx, release, err := WithRepositoryLimits(ctx, input.RepositoryID)
	if err != nil {
		return VerificationReceipt{}, err
	}
	defer release()
	return verifyManagedPoint(ctx, ManagedRepositoriesDir, input)
}

func verifyManagedPoint(ctx context.Context, config string, input VerificationRequest) (VerificationReceipt, error) {
	if !input.Valid() {
		return VerificationReceipt{}, ErrIntegrity
	}
	registry, err := openDirectory(config)
	if err != nil {
		return VerificationReceipt{}, err
	}
	defer registry.Close()
	if input.Offsite {
		remote, err := openManagedOffsiteRepository(ctx, registry.root, input.RepositoryID, true)
		if err != nil {
			return VerificationReceipt{}, errors.Join(ErrManagedRepository, err)
		}
		defer remote.close()
		manifest, err := readVerifiedOffsitePoint(ctx, remote, nil, input)
		if err != nil {
			return VerificationReceipt{}, err
		}
		receipt := verificationReceipt(input, manifest)
		disks := manifest.VerifiedDiskLayout()
		receipt.Disks = &disks
		receipt.VM = verifiedRestoreVM(manifest)
		if s3, ok := remote.(*s3Repository); ok {
			receipt.ProtectedUntil = s3.protectedUntil
		}
		return receipt, nil
	}
	repository, err := openManagedRepository(registry.root, input.RepositoryID)
	if err != nil {
		return VerificationReceipt{}, err
	}
	defer repository.Close()
	point, err := repository.OpenPoint(input.PointID)
	if err != nil {
		return VerificationReceipt{}, err
	}
	defer point.Close()
	if point.SHA256 != input.ManifestSHA256 {
		return VerificationReceipt{}, ErrIntegrity
	}
	if err := point.Verify(ctx); err != nil {
		return VerificationReceipt{}, err
	}
	return verificationReceipt(input, point.Manifest), nil
}

func verificationReceipt(input VerificationRequest, manifest Manifest) VerificationReceipt {
	return VerificationReceipt{VerificationRequest: input, VerifiedAt: time.Now().UTC(), Files: len(manifest.Files)}
}
