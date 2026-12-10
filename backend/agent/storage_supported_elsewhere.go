//go:build !linux

package agent

func directoryWritable(string) bool { return false }

func diskUsage(_ string) (used, total *int64) { return nil, nil }

func vmHostStorage(string) *VMHostStorage { return nil }
