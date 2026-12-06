//go:build !linux

package cluster

import (
	"context"
	"errors"
)

func GrantHostLiveMigrationQuorum(context.Context, LiveMigrationQuorumScope) error {
	return ErrLiveMigrationAuthority
}

func OpenHostMembership(context.Context, string) (*MembershipController, func() error, error) {
	return nil, nil, errors.New("quorum membership administration requires a Linux host")
}
func ChangeHostMembership(context.Context, string, MembershipRequest, bool) (MembershipReceipt, error) {
	return MembershipReceipt{}, ErrHostMembershipDisabled
}
