//go:build !linux

package compute

import "context"

func EnsureVMTransferRuntime(context.Context) error  { return nil }
func PrepareVMTransferRuntime(context.Context) error { return ErrExportUnavailable }
