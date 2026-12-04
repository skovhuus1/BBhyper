//go:build !linux

package compute

import "context"

func tryGuestAgentShutdown(context.Context, Definition, string) bool { return false }
