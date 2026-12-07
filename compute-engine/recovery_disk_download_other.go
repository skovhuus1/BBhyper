//go:build !linux

package compute

import "os"

func OpenRecoveryDownload(string) (*os.File, RecoveryDownload, error) {
	return nil, RecoveryDownload{}, os.ErrNotExist
}
