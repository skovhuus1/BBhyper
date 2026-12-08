//go:build !linux || (!amd64 && !arm64)

package storage

import (
	"context"
	"os"
)

func OpenVMVolumeDevice(context.Context, string, VMVolumeRef, uint64) (*os.File, error) {
	return nil, ErrZFSUnavailable
}

func OpenVMVolumeForRead(context.Context, string, VMVolumeRef, uint64) (*os.File, error) {
	return nil, ErrZFSUnavailable
}

func OpenVMReplacementVolume(context.Context, string, VMVolumeRef, uint64, string) (*os.File, error) {
	return nil, ErrZFSUnavailable
}

func CheckVMVolumeDevice(*os.File, uint64) error { return ErrZFSUnavailable }

func CheckVMVolumeReadHandle(*os.File, uint64) error { return ErrZFSUnavailable }
