//go:build !linux

package compute

import "context"

func VMFilesystemSnapshotsReady() bool { return false }

func DispatchFilesystemSnapshot(context.Context, string, FilesystemSnapshotRequest) (FilesystemSnapshotStatus, error) {
	return FilesystemSnapshotStatus{}, ErrBackupJobUnavailable
}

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

func RestoreGuestFilesystemVM(context.Context, FilesystemSnapshotRestoreRequest) (Definition, error) {
	return Definition{}, errFilesystemSnapshotUnavailable
}

func VMFilesystemSnapshotRestoreReady() bool { return false }

func DispatchFilesystemSnapshotRestore(context.Context, string, FilesystemSnapshotRestoreRequest) (FilesystemSnapshotRestoreStatus, error) {
	return FilesystemSnapshotRestoreStatus{}, ErrBackupJobUnavailable
}

func RunFilesystemSnapshotRestore(context.Context, string) error { return ErrBackupJobUnavailable }

func ReadFilesystemSnapshotCatalog(context.Context, FilesystemSnapshotCatalogQuery) (FilesystemSnapshotCatalog, error) {
	return FilesystemSnapshotCatalog{}, errFilesystemSnapshotUnavailable
}
