//go:build !linux

package compute

import "context"

const ConsoleFrameLimit = 12 << 20

func CaptureConsoleFrame(context.Context, string) ([]byte, error) {
	return nil, ErrExportUnavailable
}

func captureConsoleFrame(context.Context, string, string) ([]byte, error) {
	return nil, ErrExportUnavailable
}
