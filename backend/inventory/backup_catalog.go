package inventory

import (
	"context"
	"net"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backup-engine"
)

type BackupHost struct {
	ID                            string `json:"id"`
	Name                          string `json:"name"`
	Datacenter                    string `json:"datacenter"`
	RestoreCheckAvailable         bool   `json:"restoreCheckAvailable"`
	RestoreCheckScheduleAvailable bool   `json:"restoreCheckScheduleAvailable"`
	RemoteRestoreCheckAvailable   bool   `json:"remoteRestoreCheckAvailable"`
	OffsiteVerificationAvailable  bool   `json:"offsiteVerificationAvailable"`
	RetentionAvailable            bool   `json:"retentionAvailable"`
	CopyAvailable                 bool   `json:"copyAvailable"`
	SnapshotsAvailable            bool   `json:"snapshotsAvailable"`
	FileRecoveryAvailable         bool   `json:"fileRecoveryAvailable"`
	OffsiteFileRecoveryAvailable  bool   `json:"offsiteFileRecoveryAvailable"`
	MountAvailable                bool   `json:"mountAvailable"`
	VMRestoreAvailable            bool   `json:"vmRestoreAvailable"`
	DiskRestoreAvailable          bool   `json:"diskRestoreAvailable"`
	DiskRestoreStorageAvailable   bool   `json:"diskRestoreStorageAvailable"`
	DiskRestoreOffsiteAvailable   bool   `json:"diskRestoreOffsiteAvailable"`
}

func (s *Service) BackupHosts(ctx context.Context, organization string) ([]BackupHost, error) {
	rows, err := s.db.Query(ctx, `SELECT h.id::text,h.name,d.name,
		h.status='reachable' AND h.capabilities @> '{"vmBackupCheck":true}',
		h.status='reachable' AND h.capabilities @> '{"vmBackupCheckSchedule":true}',
		h.status='reachable' AND h.capabilities @> '{"vmBackupRemoteCheck":true}',
		h.status='reachable' AND h.capabilities @> '{"vmBackupOffsiteVerify":true}',
		h.status='reachable' AND h.capabilities @> '{"vmBackupRetention":true}',
		h.status='reachable' AND h.capabilities @> '{"vmBackupCopy":true}',
		h.status='reachable' AND h.capabilities @> '{"vmFilesystemSnapshots":true}',
		h.status='reachable' AND h.capabilities @> '{"backupFileRecovery":true}',
		h.status='reachable' AND h.capabilities @> '{"backupFileRecoveryOffsite":true}',
		h.status='reachable' AND h.capabilities @> '{"backupMount":true}',
		h.status='reachable' AND h.capabilities @> '{"vmRestore":true}',
		h.status='reachable' AND h.capabilities @> '{"backupDiskRestore":true}',
		h.status='reachable' AND h.capabilities @> '{"backupDiskRestoreStorage":true}',
		h.status='reachable' AND h.capabilities @> '{"backupDiskRestoreOffsite":true}' FROM host_connections h
		JOIN datacenters d ON d.id=h.datacenter_id WHERE h.organization_id=$1 ORDER BY d.name,h.name,h.id`, organization)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (BackupHost, error) {
		var host BackupHost
		err := row.Scan(&host.ID, &host.Name, &host.Datacenter, &host.RestoreCheckAvailable,
			&host.RestoreCheckScheduleAvailable, &host.RemoteRestoreCheckAvailable, &host.OffsiteVerificationAvailable,
			&host.RetentionAvailable, &host.CopyAvailable, &host.SnapshotsAvailable, &host.FileRecoveryAvailable, &host.OffsiteFileRecoveryAvailable,
			&host.MountAvailable, &host.VMRestoreAvailable,
			&host.DiskRestoreAvailable, &host.DiskRestoreStorageAvailable, &host.DiskRestoreOffsiteAvailable)
		return host, err
	})
}

func (s *Service) PreviewBackupRetention(ctx context.Context, organization, host string, query backup.RetentionPreviewQuery) (backup.RetentionPreviewPage, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.RetentionPreviewPage{}, err
	}
	defer client.Close()
	return client.PreviewBackupRetention(ctx, expected, query)
}

func (s *Service) RunBackupRetention(ctx context.Context, organization, host, job string, input backup.RetentionRequest) (backup.RetentionStatus, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.RetentionStatus{}, err
	}
	defer client.Close()
	return client.RunBackupRetention(ctx, expected, job, input)
}

func (s *Service) BackupCatalog(ctx context.Context, organization, host string, query backup.CatalogQuery) (backup.Catalog, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.Catalog{}, err
	}
	defer client.Close()
	return client.BackupCatalog(ctx, expected, query)
}

func (s *Service) TestS3Connection(ctx context.Context, organization, host string, input backup.S3ConnectionRequest) (backup.S3RepositoryCheck, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.S3RepositoryCheck{}, err
	}
	defer client.Close()
	return client.TestS3Connection(ctx, expected, input)
}

func (s *Service) RegisterS3Repository(ctx context.Context, organization, host string, input backup.S3RegistrationRequest) (backup.S3RepositoryCheck, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.S3RepositoryCheck{}, err
	}
	defer client.Close()
	return client.RegisterS3Repository(ctx, expected, input)
}

func (s *Service) TestSFTPConnection(ctx context.Context, organization, host string, input backup.SFTPConnectionRequest) (backup.SFTPRepositoryCheck, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.SFTPRepositoryCheck{}, err
	}
	defer client.Close()
	return client.TestSFTPConnection(ctx, expected, input)
}

func (s *Service) RegisterSFTPRepository(ctx context.Context, organization, host string, input backup.SFTPRegistrationRequest) (backup.SFTPRepositoryCheck, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.SFTPRepositoryCheck{}, err
	}
	defer client.Close()
	return client.RegisterSFTPRepository(ctx, expected, input)
}

func (s *Service) TestNFSConnection(ctx context.Context, organization, host string, input backup.NFSConnectionRequest) (backup.MountedRepositoryCheck, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.MountedRepositoryCheck{}, err
	}
	defer client.Close()
	return client.TestNFSConnection(ctx, expected, input)
}

func (s *Service) RegisterNFSRepository(ctx context.Context, organization, host string, input backup.NFSRegistrationRequest) (backup.MountedRepositoryCheck, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.MountedRepositoryCheck{}, err
	}
	defer client.Close()
	return client.RegisterNFSRepository(ctx, expected, input)
}

func (s *Service) TestSMBConnection(ctx context.Context, organization, host string, input backup.SMBConnectionRequest) (backup.MountedRepositoryCheck, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.MountedRepositoryCheck{}, err
	}
	defer client.Close()
	return client.TestSMBConnection(ctx, expected, input)
}

func (s *Service) RegisterSMBRepository(ctx context.Context, organization, host string, input backup.SMBRegistrationRequest) (backup.MountedRepositoryCheck, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.MountedRepositoryCheck{}, err
	}
	defer client.Close()
	return client.RegisterSMBRepository(ctx, expected, input)
}

func (s *Service) ListLocalBackupStorage(ctx context.Context, organization, host string) ([]backup.LocalBackupStorage, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	return client.ListLocalBackupStorage(ctx, expected)
}

func (s *Service) TestLocalRepository(ctx context.Context, organization, host string, input backup.LocalRepositoryRequest) (backup.LocalRepositoryCheck, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.LocalRepositoryCheck{}, err
	}
	defer client.Close()
	return client.TestLocalRepository(ctx, expected, input)
}

func (s *Service) RegisterLocalRepository(ctx context.Context, organization, host string, input backup.LocalRepositoryRegistration) (backup.LocalRepositoryCheck, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.LocalRepositoryCheck{}, err
	}
	defer client.Close()
	return client.RegisterLocalRepository(ctx, expected, input)
}

func (s *Service) TestWebDAVConnection(ctx context.Context, organization, host string, input backup.WebDAVConnectionRequest) (backup.WebDAVRepositoryCheck, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.WebDAVRepositoryCheck{}, err
	}
	defer client.Close()
	return client.TestWebDAVConnection(ctx, expected, input)
}

func (s *Service) RegisterWebDAVRepository(ctx context.Context, organization, host string, input backup.WebDAVRegistrationRequest) (backup.WebDAVRepositoryCheck, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.WebDAVRepositoryCheck{}, err
	}
	defer client.Close()
	return client.RegisterWebDAVRepository(ctx, expected, input)
}

func (s *Service) ConfigureNativeBackupNode(ctx context.Context, organization, host string, input backup.NativeBackupNodeCommand) (backup.NativeBackupNodeState, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.NativeBackupNodeState{}, err
	}
	defer client.Close()
	return client.ConfigureNativeBackupNode(ctx, expected, input)
}

func (s *Service) TestFTPSConnection(ctx context.Context, organization, host string, input backup.FTPSConnectionRequest) (backup.FTPSRepositoryCheck, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.FTPSRepositoryCheck{}, err
	}
	defer client.Close()
	return client.TestFTPSConnection(ctx, expected, input)
}

func (s *Service) RegisterFTPSRepository(ctx context.Context, organization, host string, input backup.FTPSRegistrationRequest) (backup.FTPSRepositoryCheck, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.FTPSRepositoryCheck{}, err
	}
	defer client.Close()
	return client.RegisterFTPSRepository(ctx, expected, input)
}

func (s *Service) TestRsyncConnection(ctx context.Context, organization, host string, input backup.RsyncConnectionRequest) (backup.RsyncRepositoryCheck, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.RsyncRepositoryCheck{}, err
	}
	defer client.Close()
	return client.TestRsyncConnection(ctx, expected, input)
}

func (s *Service) RegisterRsyncRepository(ctx context.Context, organization, host string, input backup.RsyncRegistrationRequest) (backup.RsyncRepositoryCheck, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.RsyncRepositoryCheck{}, err
	}
	defer client.Close()
	return client.RegisterRsyncRepository(ctx, expected, input)
}

func (s *Service) VerifyBackup(ctx context.Context, organization, host, job string, input backup.VerificationRequest) (backup.VerificationStatus, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.VerificationStatus{}, err
	}
	defer client.Close()
	return client.VerifyBackup(ctx, expected, job, input)
}

func (s *Service) CheckBackup(ctx context.Context, organization, host, job string, input backup.RestoreCheckRequest) (backup.RestoreCheckStatus, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.RestoreCheckStatus{}, err
	}
	defer client.Close()
	return client.CheckBackup(ctx, expected, job, input)
}

func (s *Service) CopyBackup(ctx context.Context, organization, host, job string, input backup.CopyRequest) (backup.CopyStatus, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.CopyStatus{}, err
	}
	defer client.Close()
	return client.CopyBackup(ctx, expected, job, input)
}

func (s *Service) CheckReplicaRestore(ctx context.Context, organization, host, job string, input backup.ReplicaRestoreCheckRequest) (backup.ReplicaRestoreCheckStatus, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.ReplicaRestoreCheckStatus{}, err
	}
	defer client.Close()
	return client.CheckReplicaRestore(ctx, expected, job, input)
}

func (s *Service) CheckReplicaNetwork(ctx context.Context, organization, host, job string, input backup.ReplicaNetworkExerciseRequest) (backup.ReplicaNetworkExerciseStatus, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.ReplicaNetworkExerciseStatus{}, err
	}
	defer client.Close()
	return client.CheckReplicaNetwork(ctx, expected, job, input)
}

func (s *Service) OpenReplicaExerciseParticipant(ctx context.Context, organization, host, session string) (net.Conn, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	return client.OpenReplicaExerciseParticipant(ctx, expected, session)
}
