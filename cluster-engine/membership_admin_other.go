//go:build !linux

package cluster

import (
	"context"
	"errors"
)

func OpenHostMembership(context.Context, string) (*MembershipController, func() error, error) {
	return nil, nil, errors.New("quorum membership administration requires a Linux host")
}
