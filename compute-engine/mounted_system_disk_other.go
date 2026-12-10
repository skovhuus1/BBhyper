//go:build !linux

package compute

import "context"

func ProvisionMountedSystemDisk(context.Context, Definition) error { return ErrMountedSystemDisk }
func VerifyMountedSystemDisk(context.Context, Definition) error    { return ErrMountedSystemDisk }
func RemoveMountedSystemDisk(context.Context, Definition) error    { return ErrMountedSystemDisk }

func resizeMountedSystemDisk(context.Context, Definition, uint64) error { return ErrMountedSystemDisk }

func inspectMountedSystemDisk(context.Context, Definition, ManagedVMState) (ManagedVMState, error) {
	return ManagedVMState{}, ErrMountedSystemDisk
}
