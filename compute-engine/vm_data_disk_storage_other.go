//go:build !linux

package compute

import (
	"context"
	"os"

	"virtualization-platform/backup-engine"
)

func AttachVMDataDisk(context.Context, Definition, VMDataDisk, string) (Definition, error) {
	return Definition{}, ErrVMDataDiskUnsupported
}

func SetVMDataDiskConnection(context.Context, string, string, Definition, string, string, string, bool) (Definition, error) {
	return Definition{}, ErrVMDataDiskUnsupported
}

func TransferVMDataDisk(context.Context, string, VMDataDiskTransferSpec, func(context.Context, string) (string, error)) (string, error) {
	return "", ErrVMDataDiskUnsupported
}

func RemoveVMDataDisk(context.Context, string, VMDataDiskRemovalSpec, func(context.Context, string) (string, error)) (string, error) {
	return "", ErrVMDataDiskUnsupported
}

func ResizeVMDataDisk(context.Context, string, Definition, VMDataDiskResize) (Definition, error) {
	return Definition{}, ErrDiskResizeUnsupported
}

func VMDataDiskToolsReady() bool { return false }

func VMDataStores(context.Context) ([]backup.LocalBackupStorage, error) { return nil, nil }

func RemoveMountedVMDataDisks(context.Context, Definition) error {
	return ErrVMDataDiskUnsupported
}

func VerifyRetainedVMDataDisks(Definition) error {
	return ErrVMDataDiskUnsupported
}

func prepareVMDataDiskLaunch(args []string, _ string, vm Definition, _ int, _ []*os.File) ([]string, []*os.File, error) {
	if vm.DataDiskController || vm.DataDisks != (VMDataDisks{}) {
		return nil, nil, ErrVMDataDiskUnsupported
	}
	return args, nil, nil
}
