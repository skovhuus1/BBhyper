//go:build !linux

package backup

import "context"

func TestWebDAVConnection(context.Context, WebDAVConnectionRequest) (WebDAVRepositoryCheck, error) {
	return WebDAVRepositoryCheck{}, ErrWebDAVRepository
}

func RegisterWebDAVRepository(context.Context, WebDAVRegistrationRequest) (WebDAVRepositoryCheck, error) {
	return WebDAVRepositoryCheck{}, ErrWebDAVRepository
}
