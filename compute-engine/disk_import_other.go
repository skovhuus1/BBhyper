//go:build !linux

package compute

import (
	"context"
	"errors"
)

func ConvertDisk(context.Context, string, string, string) (DiskConversion, error) {
	return DiskConversion{}, errors.New("virtual disk conversion requires a Linux host")
}

func ImportLocalVM(context.Context, Definition, string, string) (Definition, error) {
	return Definition{}, errors.New("VM import requires a Linux host")
}

func VMImportReady() bool { return false }

func PreviewDiskImport(context.Context, string) (DiskImportSource, error) {
	return DiskImportSource{}, ErrImportUnavailable
}

func PreviewVMImportExport(context.Context, VMImportExport) (DiskImportSource, error) {
	return DiskImportSource{}, ErrImportUnavailable
}

func DispatchVMImport(context.Context, string, VMImportSpec) (VMImportStatus, error) {
	return VMImportStatus{}, ErrImportUnavailable
}

func RunVMImportJob(context.Context, string) error { return ErrImportUnavailable }

func VMImportErrorCode(error) string { return "vm_import_unavailable" }
