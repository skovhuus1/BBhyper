//go:build !linux

package backup

import "context"

func TestSFTPConnection(context.Context, SFTPConnectionRequest) (SFTPRepositoryCheck, error) {
	return SFTPRepositoryCheck{}, ErrManagedRepository
}

func RegisterSFTPRepository(context.Context, SFTPRegistrationRequest) (SFTPRepositoryCheck, error) {
	return SFTPRepositoryCheck{}, ErrManagedRepository
}
