package backup

import (
	"context"
	"time"
)

func VerifyManagedPoint(ctx context.Context, input VerificationRequest) (VerificationReceipt, error) {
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
	return VerificationReceipt{VerificationRequest: input, VerifiedAt: time.Now().UTC(), Files: len(point.Manifest.Files)}, nil
}
