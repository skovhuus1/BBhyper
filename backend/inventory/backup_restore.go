package inventory

import (
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backup-engine"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
)

type BackupRestoreTarget struct {
	Available      bool                `json:"available"`
	NetworkMapping bool                `json:"networkMapping,omitempty"`
	Offsite        bool                `json:"offsite,omitempty"`
	PortGroups     []network.PortGroup `json:"portGroups"`
	ZFSPools       []storage.ZFSPool   `json:"zfsPools,omitempty"`
}

func (s *Service) BackupRestoreTarget(ctx context.Context, org, host string) (BackupRestoreTarget, error) {
	var result BackupRestoreTarget
	err := s.db.QueryRow(ctx, `SELECT status='reachable' AND capabilities @> '{"vmRestore":true}',
		capabilities @> '{"vmRestoreNetworkMapping":true}',
		capabilities @> '{"vmRestoreOffsite":true}',
		COALESCE(capabilities->'portGroups','[]'::jsonb),
		CASE WHEN status='reachable' AND capabilities @> '{"vmRestoreZfs":true}'
			THEN COALESCE(capabilities#>'{zfs,pools}','[]'::jsonb) ELSE '[]'::jsonb END
		FROM host_connections WHERE organization_id=$1 AND id=$2`, org, host).
		Scan(&result.Available, &result.NetworkMapping, &result.Offsite, &result.PortGroups, &result.ZFSPools)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, ErrNotFound
	}
	if err != nil {
		return result, err
	}
	result.PortGroups = slices.DeleteFunc(result.PortGroups, func(group network.PortGroup) bool {
		return !group.Valid() || !network.ValidRevision(group.Generation)
	})
	if result.PortGroups == nil {
		result.PortGroups = []network.PortGroup{}
	}
	result.ZFSPools = slices.DeleteFunc(result.ZFSPools, func(pool storage.ZFSPool) bool {
		return (storage.VMStorageConstraints{}).CheckPool(pool, 0) != ""
	})
	if !result.Available {
		result.ZFSPools = nil
	}
	return result, nil
}

func (s *Service) RestoreBackup(ctx context.Context, organization, host, job string, input backup.RestoreRequest) (backup.RestoreStatus, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.RestoreStatus{}, err
	}
	defer client.Close()
	result, err := client.RestoreBackup(ctx, expected, job, input)
	if err == nil && result.State == "completed" {
		s.refreshAfterOperation(ctx, organization, host)
	}
	return result, err
}

func (s *Service) RestoreBackupDisk(ctx context.Context, organization, host, job string, input backup.DiskRestoreRequest) (backup.DiskRestoreStatus, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.DiskRestoreStatus{}, err
	}
	defer client.Close()
	return client.RestoreBackupDisk(ctx, expected, job, input)
}

func (s *Service) PrepareBackupFiles(ctx context.Context, organization, host, job string, input backup.VerificationRequest) (backup.FilePreparationStatus, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.FilePreparationStatus{}, err
	}
	defer client.Close()
	return client.PrepareBackupFiles(ctx, expected, job, input)
}
