//go:build !linux && !windows

package media

import "errors"

func freeSpace(string) (uint64, error) {
	return 0, errors.New("storage capacity is unavailable on this host")
}
