//go:build !linux

package compute

import (
	"context"
	"log/slog"
)

func RunHAGuestChecks(context.Context, *slog.Logger) {}
