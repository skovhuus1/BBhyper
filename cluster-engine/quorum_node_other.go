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
func RunQuorumProvision(context.Context, QuorumProvisionRequest) (QuorumProvisionResult, error) {
	return QuorumProvisionResult{}, errQuorumProvisionReceipt
}
func RequestQuorumCertificates(context.Context, QuorumKeyRequest) (QuorumCertificateRequests, error) {
	return QuorumCertificateRequests{}, errQuorumHostPlatform
}
func InstallQuorumRuntime([]byte) error { return errQuorumHostPlatform }
func RunQuorumNode() error              { return errQuorumHostPlatform }
