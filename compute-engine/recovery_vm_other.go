//go:build !linux

package compute

import "context"

func ReconstructVM(context.Context, Definition, RecoverySystemDisk) (Definition, error) {
	return Definition{}, ErrRecoveryDiskInventoryUnavailable
}
