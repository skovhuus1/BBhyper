//go:build !linux

package backup

import "context"

func PreviewManagedRetention(context.Context, RetentionPreviewQuery) (RetentionPreviewPage, error) {
	return RetentionPreviewPage{}, ErrManagedRepository
}
