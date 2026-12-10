//go:build !linux

package compute

import "context"

func MoveStoppedVMStorage(context.Context, string, string, StorageMoveInput) (Definition, error) {
	return Definition{}, ErrStorageMoveUnsupported
}

func VMFileStorageMoveReady() bool { return false }

func VMStorageMoveReady() bool { return false }

func EnsureVMStorageMoveIdle(string, string) error { return nil }

func DispatchVMStorageMove(context.Context, string, StorageMoveSpec) (StorageMoveStatus, error) {
	return StorageMoveStatus{}, ErrStorageMoveUnavailable
}

func RunVMStorageMoveJob(context.Context, string) error {
	return ErrStorageMoveUnavailable
}
