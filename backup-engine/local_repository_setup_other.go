//go:build !linux

package backup

import "context"

func LocalBackupStorageChoices(context.Context) ([]LocalBackupStorage, error) {
	return nil, ErrLocalBackupStorage
}

func TestLocalRepository(context.Context, LocalRepositoryRequest) (LocalRepositoryCheck, error) {
	return LocalRepositoryCheck{}, ErrLocalBackupStorage
}

func RegisterLocalRepository(context.Context, LocalRepositoryRegistration) (LocalRepositoryCheck, error) {
	return LocalRepositoryCheck{}, ErrLocalBackupStorage
}
