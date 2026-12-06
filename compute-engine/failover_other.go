//go:build !linux

package compute

import (
	"context"

	"virtualization-platform/cluster-engine"
)

func ReportLocalHAReadiness(context.Context, cluster.VM) (cluster.HAReadiness, error) {
	return cluster.HAReadiness{}, ErrVMOwnership
}

func ObserveLocalHAProtectionSource(context.Context, string) (HAProtectionSource, error) {
	return HAProtectionSource{}, ErrVMOwnership
}

func EnableLocalHAActivation(context.Context) error { return ErrVMOwnership }

func ChangeLocalHAAdmission(context.Context, cluster.HAAdmissionChange) (cluster.HAAdmission, error) {
	return cluster.HAAdmission{}, ErrVMOwnership
}

func ObserveLocalHAAdmission(context.Context, string) (cluster.HAAdmissionStatus, error) {
	return cluster.HAAdmissionStatus{}, ErrVMOwnership
}

func EnableLocalHAFailover(context.Context) error { return ErrVMOwnership }

func RunHAFailover(context.Context) ([]FailoverActivationResult, error) {
	return nil, ErrVMOwnership
}

func ResumeHAActivations(context.Context) ([]FailoverActivationResult, error) {
	return nil, ErrVMOwnership
}

func RecoverApprovedVM(context.Context, HAFailoverRecovery) (FailoverActivationResult, error) {
	return FailoverActivationResult{}, ErrVMOwnership
}

func ActivateTransferredVM(context.Context, FailoverActivation) (FailoverActivationResult, error) {
	return FailoverActivationResult{}, ErrVMOwnership
}
