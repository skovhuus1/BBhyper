package backup

import (
	"context"
	"fmt"
)

func TestSMBConnection(ctx context.Context, input SMBConnectionRequest) (MountedRepositoryCheck, error) {
	if !input.Valid() {
		return MountedRepositoryCheck{}, ErrSMBConnection
	}
	credentials := smbMountCredentials(input)
	defer clear(credentials)
	return probeManagedMount(ctx, smbMountProfile(input, ""), credentials, (*mountedRepository).test)
}

func RegisterSMBRepository(ctx context.Context, input SMBRegistrationRequest) (MountedRepositoryCheck, error) {
	if !input.Valid() {
		return MountedRepositoryCheck{}, ErrSMBConnection
	}
	credentials := smbMountCredentials(input.SMBConnectionRequest)
	defer clear(credentials)
	profile := smbMountProfile(input.SMBConnectionRequest, managedMountPath(input.RepositoryID))
	profile.Name = input.Name
	return registerManagedMount(ctx, profile, credentials, input.RecoveryIdentity)
}

func smbMountProfile(input SMBConnectionRequest, mountPath string) mountedRepositoryProfile {
	return mountedRepositoryProfile{kind: mountedSMB, ID: input.RepositoryID, MountPath: mountPath, Source: input.source(),
		Version: input.Version, Security: "ntlmssp", Subdirectory: input.Subdirectory, AllowUnencryptedTransport: input.AllowUnencryptedTransport}
}

func smbMountCredentials(input SMBConnectionRequest) []byte {
	data := fmt.Appendf(nil, "username=%s\npassword=%s\n", input.User, input.Password)
	if input.Domain != "" {
		data = fmt.Appendf(data, "domain=%s\n", input.Domain)
	}
	return data
}
