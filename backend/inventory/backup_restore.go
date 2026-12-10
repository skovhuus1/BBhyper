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

type BackupReplacementVM struct {
	BackupVM
	ZFSPoolGUID      string `json:"zfsPoolGuid,omitempty"`
	MountedDataDisks bool   `json:"mountedDataDisks,omitempty"`
}

type BackupRestoreTarget struct {
	Available      bool                        `json:"available"`
	NetworkMapping bool                        `json:"networkMapping,omitempty"`
	Offsite        bool                        `json:"offsite,omitempty"`
	PortGroups     []network.PortGroup         `json:"portGroups"`
	ZFSPools       []storage.ZFSPool           `json:"zfsPools,omitempty"`
	DataStores     []backup.LocalBackupStorage `json:"dataStores,omitempty"`
	CanReplace     bool                        `json:"canReplace,omitempty"`
	ReplacementVMs []BackupReplacementVM       `json:"replacementVms,omitempty"`
}

func (s *Service) BackupRestoreTarget(ctx context.Context, org, host string, includeReplacement bool) (BackupRestoreTarget, error) {
	var result BackupRestoreTarget
	err := s.db.QueryRow(ctx, `SELECT status='reachable' AND capabilities @> '{"vmRestore":true}',
		capabilities @> '{"vmRestoreNetworkMapping":true}',
		capabilities @> '{"vmRestoreOffsite":true}',
		status='reachable' AND capabilities @> '{"vmRestoreReplacement":true}' AND $3,
		COALESCE(capabilities->'portGroups','[]'::jsonb),
		CASE WHEN status='reachable' AND capabilities @> '{"vmRestoreZfs":true}'
			THEN COALESCE(capabilities#>'{zfs,pools}','[]'::jsonb) ELSE '[]'::jsonb END,
		COALESCE(capabilities->'vmRestoreDataStores','[]'::jsonb)
		FROM host_connections WHERE organization_id=$1 AND id=$2`, org, host, includeReplacement).
		Scan(&result.Available, &result.NetworkMapping, &result.Offsite, &result.CanReplace, &result.PortGroups, &result.ZFSPools, &result.DataStores)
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
		result.DataStores = nil
	} else if len(result.DataStores) != 0 {
		// A mount can disappear between inventory observations. Keep the
		// destinations the agent can still open and show their live capacity.
		observed := result.DataStores
		result.DataStores = nil
		if current, err := s.ListLocalBackupStorage(ctx, org, host); err == nil {
			for _, datastore := range current {
				if slices.ContainsFunc(observed, func(candidate backup.LocalBackupStorage) bool {
					return candidate.ID == datastore.ID && candidate.Valid()
				}) {
					result.DataStores = append(result.DataStores, datastore)
				}
			}
		}
	}
	if result.CanReplace {
		rows, err := s.db.Query(ctx, `SELECT external_id,trim(observed_state->>'name'),observed_state->>'configurationRevision',
			COALESCE(observed_state->>'systemDiskZfsPoolGuid',''),
			jsonb_path_exists(observed_state, '$.dataDisks[*].storageId ? (@ != "")')
			FROM host_resources WHERE host_id=$1 AND kind='vm' AND present AND observation_valid
			AND observed_state->>'status'='stopped' AND NOT observed_state @> '{"clustered":true}'
			AND COALESCE(observed_state->>'systemDiskStorageId','')=''
			AND NOT observed_state @> '{"protection":{"delete":true}}'
			AND (NOT jsonb_path_exists(observed_state, '$.dataDisks[*].storageId ? (@ != "")') OR EXISTS (
				SELECT 1 FROM host_connections h WHERE h.id=$1 AND h.capabilities @> '{"vmRestoreMountedReplace":true}'))
			AND (COALESCE(observed_state->>'systemDiskZfsPoolGuid','')='' OR EXISTS (
				SELECT 1 FROM host_connections h WHERE h.id=$1 AND h.capabilities @> '{"vmRestoreReplacementZfs":true}'))
			AND observed_state->>'configurationRevision' ~ '^[0-9a-f]{64}$'
			ORDER BY observed_state->>'name',external_id`, host)
		if err != nil {
			return result, err
		}
		result.ReplacementVMs, err = pgx.AppendRows(make([]BackupReplacementVM, 0), rows, func(row pgx.CollectableRow) (BackupReplacementVM, error) {
			var vm BackupReplacementVM
			err := row.Scan(&vm.ID, &vm.Name, &vm.Revision, &vm.ZFSPoolGUID, &vm.MountedDataDisks)
			return vm, err
		})
		if err != nil {
			return result, err
		}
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
