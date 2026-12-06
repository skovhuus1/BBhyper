//go:build !linux

package compute

import "context"

func PrepareManagementGatewayRuntime(context.Context) error { return ErrExportUnavailable }
