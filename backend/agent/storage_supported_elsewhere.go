//go:build !linux

package agent

func diskUsage(_ string) (used, total *int64) { return nil, nil }
