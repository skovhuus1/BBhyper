//go:build !linux

package backup

import "context"

func TestNFSConnection(context.Context, NFSConnectionRequest) (NFSRepositoryCheck, error) {
	return NFSRepositoryCheck{}, ErrNFSConnection
}

func RegisterNFSRepository(context.Context, NFSRegistrationRequest) (NFSRepositoryCheck, error) {
	return NFSRepositoryCheck{}, ErrNFSConnection
}

func RefreshManagedNFSMounts(context.Context) {}
