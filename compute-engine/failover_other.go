//go:build !linux

package compute

import "context"

func EnableLocalHAActivation(context.Context) error { return ErrVMOwnership }

func ResumeHAActivations(context.Context) ([]FailoverActivationResult, error) {
	return nil, ErrVMOwnership
}

func RecoverApprovedVM(context.Context, HAFailoverRecovery) (FailoverActivationResult, error) {
	return FailoverActivationResult{}, ErrVMOwnership
}

func ActivateTransferredVM(context.Context, FailoverActivation) (FailoverActivationResult, error) {
	return FailoverActivationResult{}, ErrVMOwnership
}
