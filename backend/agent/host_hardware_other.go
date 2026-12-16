//go:build !linux

package agent

import "context"

func readHostHardware(context.Context, metricClock) *HostHardware { return nil }
