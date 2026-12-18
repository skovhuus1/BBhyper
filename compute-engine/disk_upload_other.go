//go:build !linux

package compute

import "context"

func WriteDiskUpload(context.Context, string, string, int64, []byte, string) error {
	return ErrImportUnavailable
}
