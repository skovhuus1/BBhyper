//go:build linux

package cluster

import (
	"context"
	"errors"
	"os"
)

func OpenHostMembership(ctx context.Context, clusterID string) (*MembershipController, func() error, error) {
	if os.Geteuid() != 0 {
		return nil, nil, errors.New("quorum membership administration requires root")
	}
	config, err := readHostOwnership("/etc/bbhyper/quorum-admin", clusterID)
	if err != nil {
		return nil, nil, err
	}
	return OpenMembershipController(ctx, clusterID, config)
}
