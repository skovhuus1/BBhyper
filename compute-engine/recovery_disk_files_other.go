//go:build !linux

package compute

func RecoveryDiskFileBrowserReady() bool { return false }
