//go:build !linux

package compute

import (
	"errors"
	"os"
)

func diskAvailableBytes(string) (uint64, error) {
	return 0, errors.New("system disk provisioning requires Linux")
}

func allocatedDiskBytes(os.FileInfo) *int64 { return nil }
func diskSupportsDiscard(string) bool       { return false }
