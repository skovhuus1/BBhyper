//go:build !linux

package cluster

import "context"

func EnableHostHAActivation(context.Context, string) error {
	return errQuorumHostPlatform
}

func ChangeHostHAProtection(context.Context, string, HAProtectionChange) (HAProtection, error) {
	return HAProtection{}, errQuorumHostPlatform
}

func ReadHostHAProtection(context.Context, VM) (HAProtection, error) {
	return HAProtection{}, errQuorumHostPlatform
}

func ListHostHAProtection(context.Context, string) ([]HAProtection, error) {
	return nil, errQuorumHostPlatform
}

func ObserveHostHAOutages(context.Context, string) (HAOutageSnapshot, error) {
	return HAOutageSnapshot{}, errQuorumHostPlatform
}
