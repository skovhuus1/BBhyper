//go:build !linux

package update

func HostRestartBootID() string { return "" }

func HostRestartStatus(string) (*HostRestartReceipt, error) { return nil, ErrHostRestartChanged }
