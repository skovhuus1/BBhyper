//go:build !linux

package backup

import "context"

func TestS3Connection(context.Context, S3ConnectionRequest) (S3RepositoryCheck, error) {
	return S3RepositoryCheck{}, ErrManagedRepository
}

func RegisterS3Repository(context.Context, S3RegistrationRequest) (S3RepositoryCheck, error) {
	return S3RepositoryCheck{}, ErrManagedRepository
}
