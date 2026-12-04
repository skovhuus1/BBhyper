//go:build !linux

package compute

import "context"

func StartGuestFilesystemSnapshot(context.Context, string, string) (string, error) {
	return "", errFilesystemSnapshotUnavailable
}

func RunGuestFilesystemSnapshot(context.Context, string) error {
	return errFilesystemSnapshotUnavailable
}

func RecoverGuestFilesystemSnapshot(context.Context, string) error {
	return errFilesystemSnapshotUnavailable
}
