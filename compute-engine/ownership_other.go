//go:build !linux

package compute

import (
	"context"

	"virtualization-platform/cluster-engine"
)

func EnableLocalHostHeartbeat(context.Context) (cluster.HostPresence, error) {
	return cluster.HostPresence{}, ErrVMOwnership
}

func ChangeLocalHAProtection(context.Context, cluster.HAProtectionChange) (cluster.HAProtection, error) {
	return cluster.HAProtection{}, ErrVMOwnership
}

func TransferVMOwnership(context.Context, string, cluster.Claim) (cluster.Claim, error) {
	return cluster.Claim{}, ErrVMOwnership
}

func InstallVMOwnershipEnrollment(context.Context, cluster.OwnershipEnrollment) error {
	return ErrVMOwnership
}

func RegisterVMOwnership(context.Context, string, string, string) (cluster.Claim, error) {
	return cluster.Claim{}, ErrVMOwnership
}

func ProtectVMOwnership(context.Context, VMOwnershipRegistration) error {
	return ErrVMOwnership
}

func InspectPlannedVMRestart(context.Context, string, PlannedRestartWitness) (*cluster.PlannedVMRestart, error) {
	return nil, ErrVMOwnership
}

func AdoptPlannedVMRestart(context.Context, cluster.PlannedVMRestart, PlannedRestartWitness) error {
	return ErrVMOwnership
}

func ConfigureLocalQuorumNode(context.Context, cluster.QuorumNodeBundle) error {
	return ErrVMOwnership
}

func ProvisionLocalQuorumNode(context.Context, cluster.QuorumProvisionRequest) (cluster.QuorumProvisionResult, error) {
	return cluster.QuorumProvisionResult{}, ErrVMOwnership
}

func GenerateLocalQuorumRequests(context.Context, cluster.QuorumKeyRequest) (cluster.QuorumCertificateRequests, error) {
	return cluster.QuorumCertificateRequests{}, ErrVMOwnership
}

func CheckVMOwnership(_ context.Context, d Definition) error {
	if d.Clustered() {
		return ErrVMOwnership
	}
	return nil
}

func AuthorizeVMStartup(ctx context.Context, d Definition, _ string) error {
	return CheckVMOwnership(ctx, d)
}

func checkVMOwnershipPermit(d Definition, _ string) error {
	return CheckVMOwnership(context.Background(), d)
}

func incomingMigrationLaunch(d Definition, directory string) (*LiveMigrationVMRequest, error) {
	return nil, checkVMOwnershipPermit(d, directory)
}
