//go:build !linux

package network

import (
	"context"
	"errors"
	"net/netip"
)

var errLinux = errors.New("BBHyper virtual switching requires a Linux host")

func Available(context.Context) bool { return false }

func CheckExistingSwitch(context.Context) error { return errLinux }

func HasVLANPort(context.Context, uint16) (bool, error) { return false, errLinux }

func WithGroupLock(context.Context, string, func() error) error { return errLinux }

func PreparePort(context.Context, string, uint16, string, string, uint32, GuestPolicy) error {
	return errLinux
}

func PrepareVMPorts(context.Context, string, string, []VMPort) error     { return errLinux }
func EnsureLiveVMPortLocked(context.Context, string, VMPort, bool) error { return errLinux }
func ReleaseVMPorts(context.Context, string, []VMPort) error             { return errLinux }

func GuestPolicyAvailable(context.Context) bool                     { return false }
func GuestPolicyObserved(context.Context, string, GuestPolicy) bool { return false }
func DefaultLANUplink(context.Context) (UplinkVLAN, bool, bool)     { return UplinkVLAN{}, false, false }
func PreviewSharedLAN(context.Context, uint16) (SharedLANPlan, error) {
	return SharedLANPlan{}, errLinux
}
func ApplySharedLAN(context.Context, uint16, string) (SharedLANState, error) {
	return SharedLANState{}, errLinux
}
func ConfirmSharedLAN(context.Context, string) (SharedLANState, error) {
	return SharedLANState{}, errLinux
}
func ConfirmSharedLANFrom(context.Context, string, netip.Addr, netip.Addr) (SharedLANState, error) {
	return SharedLANState{}, errLinux
}
func RollbackSharedLAN(context.Context, string) (SharedLANState, error) {
	return SharedLANState{}, errLinux
}
func GetSharedLANState(context.Context) (SharedLANState, error) { return SharedLANState{}, errLinux }
func PrepareSharedLANBoot(context.Context) error                { return errLinux }
func WatchSharedLAN(context.Context) error                      { return errLinux }
func GuestUplinks(context.Context) ([]UplinkObservation, error) { return nil, errLinux }
func PreviewUplink(context.Context, string, UplinkChange) (UplinkPlan, error) {
	return UplinkPlan{}, errLinux
}
func ApplyUplink(context.Context, string, UplinkPlan) error { return errLinux }
func RestoreGuestUplinks(context.Context) error             { return errLinux }
func ReleasePort(context.Context, string, bool) error       { return errLinux }

func PreviewVXLAN(context.Context, uint16, *VXLAN) (VXLANPreview, error) {
	return VXLANPreview{}, errLinux
}

func ApplyVXLAN(context.Context, VXLANPlan) (VXLANPlan, error) { return VXLANPlan{}, errLinux }

func InspectVXLAN(context.Context, uint16) (VXLANObservation, error) {
	return VXLANObservation{}, errLinux
}
