//go:build !linux

package compute

import "context"

func MoveStoppedVMStorage(context.Context, string, string, StorageMoveInput) (Definition, error) {
	return Definition{}, ErrStorageMoveUnsupported
}
