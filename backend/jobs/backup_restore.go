package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backup-engine"
	"virtualization-platform/storage-engine"
)

const RestoreBackup = "backup.restore"
const RestoreBackupPermission = "backups.restore"
const backupRestoreOnHost = "backup_restore_on_host"
const backupReplacementUnconfirmed = "backup_restore_replacement_unconfirmed"
const backupReplacementPermission = "backup_restore_replacement_permission"

func (s *Service) SubmitBackupRestore(ctx context.Context, actor auth.User, host, id string, input backup.RestoreRequest) (Job, error) {
	if !agent.ValidID(host) || !agent.ValidID(id) || !input.Valid() || input.VMID == id {
		return Job{}, ErrInvalid
	}
	if input.VMID != "" && (!actor.Can(RestoreBackupPermission) || !actor.Can(DeleteDiskPermission)) {
		return Job{}, ErrDeleteDiskPermission
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, actor.OrganizationID, host); err != nil {
			return err
		}
		if input.VMID != "" {
			if err := lockVMStorageRequest(ctx, tx, id); err != nil {
				return err
			}
		}
		var existing string
		err := tx.QueryRow(ctx, "SELECT id::text FROM jobs WHERE organization_id=$1 AND id=$2 AND kind=$3",
			actor.OrganizationID, id, RestoreBackup).Scan(&existing)
		if errors.Is(err, pgx.ErrNoRows) {
			var available, occupied, networkMapping, offsite, zfs bool
			var pools []storage.ZFSPool
			var dataStores []backup.LocalBackupStorage
			err = tx.QueryRow(ctx, `SELECT status='reachable' AND capabilities @> '{"vmRestore":true}',
				EXISTS(SELECT 1 FROM host_resources WHERE host_id=$1 AND present AND kind='vm' AND external_id=$2),
				capabilities @> '{"vmRestoreNetworkMapping":true}', capabilities @> '{"vmRestoreOffsite":true}',
				capabilities @> '{"vmRestoreZfs":true}', COALESCE(capabilities#>'{zfs,pools}','[]'::jsonb),
				COALESCE(capabilities->'vmRestoreDataStores','[]'::jsonb)
				FROM host_connections WHERE id=$1 AND organization_id=$3`, host, id, actor.OrganizationID).
				Scan(&available, &occupied, &networkMapping, &offsite, &zfs, &pools, &dataStores)
			if err != nil {
				return err
			}
			if !available || (input.AdditionalNetworks != "" && !networkMapping) || (input.Offsite && !offsite) {
				return ErrPowerUnavailable
			}
			if occupied {
				return ErrConflict
			}
			if input.VMID != "" {
				if err := requireBackupReplacement(ctx, tx, actor.OrganizationID, host, input); err != nil {
					return err
				}
			}
			if input.ZFSPoolGUID != "" && (!zfs || !slices.ContainsFunc(pools, func(pool storage.ZFSPool) bool {
				return pool.GUID == input.ZFSPoolGUID && (storage.VMStorageConstraints{}).CheckPool(pool, 0) == ""
			})) {
				return agent.VMError{Code: storage.VMStoragePoolUnavailable}
			}
			if input.DataStorageID != "" && !slices.ContainsFunc(dataStores, func(datastore backup.LocalBackupStorage) bool {
				return datastore.ID == input.DataStorageID && datastore.Valid()
			}) {
				return agent.VMError{Code: backup.RestoreDataStorageUnavailable}
			}
			network := agent.VMRequest{NetworkVLAN: input.NetworkVLAN, NetworkGeneration: input.NetworkGeneration}
			if err := bindVMPortGroup(ctx, tx, host, id, RestoreBackup, &network); err != nil {
				return err
			}
			for _, mapping := range input.AdditionalNetworks.Items() {
				destination := agent.VMRequest{NetworkVLAN: mapping.VLAN, NetworkGeneration: mapping.Generation}
				if err := bindVMPortGroup(ctx, tx, host, id, RestoreBackup, &destination); err != nil {
					return err
				}
			}
			if input.VMID != "" {
				job, err = enqueueVMChange(ctx, tx, actor, host, id, input.VMID, RestoreBackup, input)
				return err
			}
		} else if err != nil {
			return err
		}
		job, _, err = enqueue(ctx, tx, actor, host, id, RestoreBackup, input)
		return err
	})
	return job, err
}

func requireBackupReplacement(ctx context.Context, tx pgx.Tx, org, host string, input backup.RestoreRequest) error {
	var available, stopped, compatible, protected bool
	var name, revision string
	err := tx.QueryRow(ctx, `SELECT h.capabilities @> '{"vmRestoreReplacement":true}' AND r.observation_valid,
		COALESCE(r.observed_state->>'status'='stopped',false),
		(COALESCE(r.observed_state->>'systemDiskZfsPoolGuid','')='' OR h.capabilities @> '{"vmRestoreReplacementZfs":true}')
		AND COALESCE(r.observed_state->>'systemDiskStorageId','')=''
		AND NOT r.observed_state @> '{"clustered":true}'
		AND (NOT jsonb_path_exists(r.observed_state, '$.dataDisks[*].storageId ? (@ != "")')
			OR h.capabilities @> '{"vmRestoreMountedReplace":true}'),
		r.observed_state @> '{"protection":{"delete":true}}',
		COALESCE(r.observed_state->>'name',''), COALESCE(r.observed_state->>'configurationRevision','')
		FROM host_connections h JOIN host_resources r ON r.host_id=h.id
		WHERE h.organization_id=$1 AND h.id=$2 AND r.kind='vm' AND r.external_id=$3 AND r.present FOR UPDATE OF r`,
		org, host, input.VMID).Scan(&available, &stopped, &compatible, &protected, &name, &revision)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return agent.VMError{Code: "backup_restore_target_changed"}
	case err != nil:
		return err
	case !available || !compatible:
		return agent.VMError{Code: "backup_restore_target_unsupported"}
	case protected:
		return agent.VMError{Code: "backup_restore_target_protected"}
	case !stopped:
		return agent.VMError{Code: "backup_restore_target_running"}
	case revision != input.ReplaceRevision || strings.TrimSpace(name) != input.ConfirmName:
		return agent.VMError{Code: "backup_restore_target_changed"}
	}
	return nil
}

func (s *Service) authorizeBackupReplacementDispatch(ctx context.Context, job Job, lease string) error {
	record, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return pgx.BeginFunc(record, s.db, func(tx pgx.Tx) error {
		for _, permission := range []string{RestoreBackupPermission, DeleteDiskPermission} {
			allowed, err := organizationPermission(record, tx, job.OrganizationID, job.ActorID, permission)
			if err != nil {
				return err
			}
			if !allowed {
				return agent.VMError{Code: backupReplacementPermission}
			}
		}
		change, err := tx.Exec(record, `UPDATE jobs SET phase=$3,lease_until=now()+interval '60 seconds'
			WHERE id=$1 AND lease_token=$2 AND status='running' AND lease_until>now()`, job.ID, lease, backupRestoreOnHost)
		if err != nil {
			return err
		}
		if change.RowsAffected() != 1 {
			return ErrConflict
		}
		return nil
	})
}

func (s *Service) ResumeBackupReplacement(ctx context.Context, actor auth.User, id string) error {
	if !actor.Can(RestoreBackupPermission) || !actor.Can(DeleteDiskPermission) {
		return ErrDeleteDiskPermission
	}
	return s.resumeRecoverableHostJob(ctx, actor, id, RestoreBackup, "", ErrConflict)
}

func (s *Service) BackupRestoreHistory(ctx context.Context, org, host, repository, point string) ([]Job, error) {
	if !agent.ValidID(host) || !backup.ValidID(repository) || !backup.ValidID(point) {
		return nil, ErrInvalid
	}
	return s.backupHistory(ctx, org, host, RestoreBackup, repository, point, nil)
}

func (s *Service) runBackupRestore(ctx context.Context, job Job, lease string) (*backup.RestoreReceipt, error) {
	var input backup.RestoreRequest
	if err := json.Unmarshal(job.Request, &input); err != nil || !input.Valid() {
		return nil, agent.VMError{Code: "invalid_backup_restore"}
	}
	if s.restoreBackup == nil {
		return nil, agent.VMError{Code: "backup_restore_unavailable"}
	}
	if input.VMID != "" && job.Phase != backupRestoreOnHost {
		if err := s.authorizeBackupReplacementDispatch(ctx, job, lease); err != nil {
			return nil, err
		}
	}
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	status, err := s.restoreBackup(work, job.OrganizationID, job.HostID, job.ID, input)
	if err != nil {
		return nil, err
	}
	if !status.Valid(job.ID, input) {
		return nil, agent.ErrProtocol
	}
	switch status.State {
	case "pending":
		timeout := 12*time.Hour + 2*time.Minute
		if input.Offsite {
			timeout += 11 * time.Hour
		}
		if job.StartedAt != nil && time.Since(*job.StartedAt) > timeout {
			if input.VMID != "" {
				return nil, agent.VMError{Code: backupReplacementUnconfirmed}
			}
			return nil, agent.VMError{Code: "backup_restore_timeout"}
		}
		return nil, hostJobPending{backupRestoreOnHost}
	case "failed":
		return nil, agent.VMError{Code: status.ErrorCode}
	default:
		return status.Receipt, nil
	}
}
