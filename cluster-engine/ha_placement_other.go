//go:build !linux

package cluster

import "context"

func ReadHostHAPlacement(context.Context, VM) (HAPlacement, error) {
	return HAPlacement{}, errQuorumHostPlatform
}
