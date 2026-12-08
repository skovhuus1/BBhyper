//go:build !linux

package agent

func readHostHardware(metricClock) *HostHardware { return nil }
