//go:build !linux

package compute

import "context"

func CheckVMOwnership(_ context.Context, d Definition) error {
	if d.Version == ClusterVersion {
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
