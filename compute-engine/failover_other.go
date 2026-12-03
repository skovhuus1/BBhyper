//go:build !linux

package compute

import "context"

func RecoverApprovedVM(context.Context, HAFailoverRecovery) (FailoverActivationResult, error) {
	return FailoverActivationResult{}, ErrVMOwnership
}

func ActivateTransferredVM(context.Context, FailoverActivation) (FailoverActivationResult, error) {
	return FailoverActivationResult{}, ErrVMOwnership
}
