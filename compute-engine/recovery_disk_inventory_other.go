//go:build !linux

package compute

import "context"

func ReadRecoveryDisks(context.Context) (RecoveryDiskInventory, error) {
	return RecoveryDiskInventory{}, ErrRecoveryDiskInventoryUnavailable
}
