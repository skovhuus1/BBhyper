//go:build !linux

package backup

import "context"

func TestNFSConnection(context.Context, NFSConnectionRequest) (MountedRepositoryCheck, error) {
	return MountedRepositoryCheck{}, ErrNFSConnection
}

func RegisterNFSRepository(context.Context, NFSRegistrationRequest) (MountedRepositoryCheck, error) {
	return MountedRepositoryCheck{}, ErrNFSConnection
}

func TestSMBConnection(context.Context, SMBConnectionRequest) (MountedRepositoryCheck, error) {
	return MountedRepositoryCheck{}, ErrSMBConnection
}

func RegisterSMBRepository(context.Context, SMBRegistrationRequest) (MountedRepositoryCheck, error) {
	return MountedRepositoryCheck{}, ErrSMBConnection
}

func RefreshManagedBackupMounts(context.Context) {}
