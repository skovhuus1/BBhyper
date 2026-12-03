//go:build !linux

package cluster

import (
	"context"
	"errors"
)

var errQuorumHostPlatform = errors.New("quorum node provisioning requires Linux")

func ConfigureQuorumNode(context.Context, string, QuorumNodeBundle) error {
	return errQuorumHostPlatform
}
func InstallQuorumRuntime([]byte) error { return errQuorumHostPlatform }
func RunQuorumNode() error              { return errQuorumHostPlatform }
