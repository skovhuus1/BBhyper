//go:build !linux

package compute

import "context"

func ActivateTransferredVM(context.Context, FailoverActivation) (FailoverActivationResult, error) {
	return FailoverActivationResult{}, ErrVMOwnership
}
