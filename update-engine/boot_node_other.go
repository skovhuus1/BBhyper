//go:build !linux

package update

import "errors"

func BootNodeUpdateStatus() (*BootNodeUpdate, error) {
	return nil, errors.New("boot updates require a Linux BBHyper node")
}
