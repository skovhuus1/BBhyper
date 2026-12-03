//go:build !linux

package storage

import "context"

func ObserveMultipath(context.Context) MultipathInventory {
	return MultipathInventory{State: "unsupported"}
}

func ChangeMultipathPath(context.Context, MultipathPathChange) (MultipathPathResult, error) {
	return MultipathPathResult{}, ErrMultipathUnavailable
}
