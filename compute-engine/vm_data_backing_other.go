//go:build !linux

package compute

import (
	"context"
	"os"
)

func ObserveVMDataDiskStorage(context.Context, string, ManagedVMState, VMDataDisk) VMDiskObservation {
	return VMDiskObservation{}
}

func observeLocalSystemDisk(*os.Root, string) VMDiskObservation { return VMDiskObservation{} }
