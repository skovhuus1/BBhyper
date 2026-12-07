//go:build !linux

package compute

import (
	"context"
	"os"
)

func AttachLocalVMDataDisk(context.Context, Definition, VMDataDisk, string) (Definition, error) {
	return Definition{}, ErrVMDataDiskUnsupported
}

func VerifyRetainedVMDataDisks(Definition) error {
	return ErrVMDataDiskUnsupported
}

func prepareVMDataDiskLaunch(args []string, _ string, vm Definition, _ int) ([]string, []*os.File, error) {
	if vm.DataDiskController || vm.DataDisks != (VMDataDisks{}) {
		return nil, nil, ErrVMDataDiskUnsupported
	}
	return args, nil, nil
}
