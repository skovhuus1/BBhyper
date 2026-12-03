//go:build !linux

package cluster

import "context"

func RunHostHeartbeat(context.Context) error {
	return errQuorumHostPlatform
}

func ObserveLocalHostPresence(context.Context, string) (HostPresence, error) {
	return HostPresence{}, errQuorumHostPlatform
}

func EnableHostHeartbeat(context.Context, NodeBoot) (HostPresence, error) {
	return HostPresence{}, errQuorumHostPlatform
}
