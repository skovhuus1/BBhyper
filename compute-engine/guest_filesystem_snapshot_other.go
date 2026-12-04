//go:build !linux

package compute

import "context"

func StartGuestFilesystemSnapshot(context.Context, string, string) (string, error) {
	return "", errFilesystemSnapshotUnavailable
}

func StartGuestFilesystemRotation(context.Context, string, string, string, int) (string, error) {
	return "", errFilesystemSnapshotUnavailable
}

func RunGuestFilesystemSnapshot(context.Context, string) error {
	return errFilesystemSnapshotUnavailable
}

func RecoverGuestFilesystemSnapshot(context.Context, string) error {
	return errFilesystemSnapshotUnavailable
}

func RestoreGuestFilesystemDisk(context.Context, string, string, string) (DiskConversion, error) {
	return DiskConversion{}, errFilesystemSnapshotUnavailable
}
