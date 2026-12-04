//go:build !linux

package backup

import "context"

func TestFTPSConnection(context.Context, FTPSConnectionRequest) (FTPSRepositoryCheck, error) {
	return FTPSRepositoryCheck{}, ErrFTPSRepository
}

func RegisterFTPSRepository(context.Context, FTPSRegistrationRequest) (FTPSRepositoryCheck, error) {
	return FTPSRepositoryCheck{}, ErrFTPSRepository
}
