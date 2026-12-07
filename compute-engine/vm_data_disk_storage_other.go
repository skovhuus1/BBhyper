//go:build !linux

package compute

import "os"

func prepareVMDataDiskLaunch(args []string, _ string, vm Definition, _ int) ([]string, []*os.File, error) {
	if vm.DataDiskController || vm.DataDisks != (VMDataDisks{}) {
		return nil, nil, ErrVMDataDiskUnsupported
	}
	return args, nil, nil
}
