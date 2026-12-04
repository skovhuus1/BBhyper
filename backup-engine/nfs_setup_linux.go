package backup

import "context"

func TestNFSConnection(ctx context.Context, input NFSConnectionRequest) (MountedRepositoryCheck, error) {
	if !input.Valid() {
		return MountedRepositoryCheck{}, ErrNFSConnection
	}
	return probeManagedMount(ctx, nfsMountProfile(input, ""), nil, (*mountedRepository).test)
}

func RegisterNFSRepository(ctx context.Context, input NFSRegistrationRequest) (MountedRepositoryCheck, error) {
	if !input.Valid() {
		return MountedRepositoryCheck{}, ErrNFSConnection
	}
	profile := nfsMountProfile(input.NFSConnectionRequest, managedMountPath(input.RepositoryID))
	profile.Name = input.Name
	return registerManagedMount(ctx, profile, nil, input.RecoveryIdentity)
}

func nfsMountProfile(input NFSConnectionRequest, mountPath string) mountedRepositoryProfile {
	return mountedRepositoryProfile{kind: mountedNFS, ID: input.RepositoryID, MountPath: mountPath,
		Source: input.source(), Version: input.Version, Security: input.Security}
}
