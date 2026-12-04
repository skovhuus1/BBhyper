//go:build !linux

package backup

import "context"

func TestRsyncConnection(context.Context, RsyncConnectionRequest) (RsyncRepositoryCheck, error) {
	return RsyncRepositoryCheck{}, ErrRsyncRepository
}

func RegisterRsyncRepository(context.Context, RsyncRegistrationRequest) (RsyncRepositoryCheck, error) {
	return RsyncRepositoryCheck{}, ErrRsyncRepository
}
