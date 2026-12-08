package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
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

func (s *Service) SubmitBackupRestore(ctx context.Context, actor auth.User, host, id string, input backup.RestoreRequest) (Job, error) {
	if !agent.ValidID(host) || !agent.ValidID(id) || !input.Valid() {
		return Job{}, ErrInvalid
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, actor.OrganizationID, host); err != nil {
			return err
		}
		var existing string
		err := tx.QueryRow(ctx, "SELECT id::text FROM jobs WHERE organization_id=$1 AND id=$2 AND kind=$3",
			actor.OrganizationID, id, RestoreBackup).Scan(&existing)
		if errors.Is(err, pgx.ErrNoRows) {
			var available, occupied, networkMapping, offsite, zfs bool
			var pools []storage.ZFSPool
			err = tx.QueryRow(ctx, `SELECT status='reachable' AND capabilities @> '{"vmRestore":true}',
				EXISTS(SELECT 1 FROM host_resources WHERE host_id=$1 AND present AND kind='vm' AND external_id=$2),
				capabilities @> '{"vmRestoreNetworkMapping":true}', capabilities @> '{"vmRestoreOffsite":true}',
				capabilities @> '{"vmRestoreZfs":true}', COALESCE(capabilities#>'{zfs,pools}','[]'::jsonb)
				FROM host_connections WHERE id=$1 AND organization_id=$3`, host, id, actor.OrganizationID).Scan(&available, &occupied, &networkMapping, &offsite, &zfs, &pools)
			if err != nil {
				return err
			}
			if !available || (input.AdditionalNetworks != "" && !networkMapping) || (input.Offsite && !offsite) {
				return ErrPowerUnavailable
			}
			if occupied {
				return ErrConflict
			}
			if input.ZFSPoolGUID != "" && (!zfs || !slices.ContainsFunc(pools, func(pool storage.ZFSPool) bool {
				return pool.GUID == input.ZFSPoolGUID && (storage.VMStorageConstraints{}).CheckPool(pool, 0) == ""
			})) {
				return agent.VMError{Code: storage.VMStoragePoolUnavailable}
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
		} else if err != nil {
			return err
		}
		job, _, err = enqueue(ctx, tx, actor, host, id, RestoreBackup, input)
		return err
	})
	return job, err
}

func (s *Service) BackupRestoreHistory(ctx context.Context, org, host, repository, point string) ([]Job, error) {
	if !agent.ValidID(host) || !backup.ValidID(repository) || !backup.ValidID(point) {
		return nil, ErrInvalid
	}
	return s.backupHistory(ctx, org, host, RestoreBackup, repository, point, nil)
}

func (s *Service) runBackupRestore(ctx context.Context, job Job) (*backup.RestoreReceipt, error) {
	var input backup.RestoreRequest
	if err := json.Unmarshal(job.Request, &input); err != nil || !input.Valid() {
		return nil, agent.VMError{Code: "invalid_backup_restore"}
	}
	if s.restoreBackup == nil {
		return nil, agent.VMError{Code: "backup_restore_unavailable"}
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
			return nil, agent.VMError{Code: "backup_restore_timeout"}
		}
		return nil, hostJobPending{backupRestoreOnHost}
	case "failed":
		return nil, agent.VMError{Code: status.ErrorCode}
	default:
		return status.Receipt, nil
	}
}
