//go:build !linux

package compute

import (
	"context"
	"errors"
	"os"
)

func ExportLocalVM(context.Context, string, string) (VMExport, error) {
	return VMExport{}, errors.New("VM export requires a Linux host")
}

func VMExportReady() bool { return false }

func DispatchVMExport(context.Context, string, VMExportSpec) (VMExportStatus, error) {
	return VMExportStatus{}, ErrExportUnavailable
}

func RunVMExportJob(context.Context, string) error { return ErrExportUnavailable }

func OpenVMExport(string) (*os.File, VMExportArtifact, error) {
	return nil, VMExportArtifact{}, ErrExportUnavailable
}

func VMExportErrorCode(error) string { return "vm_export_unavailable" }
