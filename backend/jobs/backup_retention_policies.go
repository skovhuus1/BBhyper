package jobs

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backup-engine"
)

var ErrBackupRetentionScope = errors.New("an enabled retention policy covers this scope")

type BackupRetentionPolicyInput struct {
	Revision      string                 `json:"revision,omitempty"`
	Enabled       bool                   `json:"enabled"`
	Cron          string                 `json:"cron"`
	Policy        backup.RetentionPolicy `json:"policy"`
	ReclaimBlocks bool                   `json:"reclaimBlocks"`
}

type BackupRetentionPolicy struct {
	ID              string    `json:"id"`
	NextRunAt       time.Time `json:"nextRunAt"`
	LastOutcome     string    `json:"lastOutcome,omitempty"`
	LastRunStatus   string    `json:"lastRunStatus,omitempty"`
	LastError       string    `json:"lastError,omitempty"`
	LastExpiryJobID string    `json:"lastExpiryJobId,omitempty"`
	LastReclaimID   string    `json:"lastReclaimJobId,omitempty"`
	BackupRetentionPolicyInput
}

const backupRetentionPolicySelect = `SELECT p.id::text,p.next_run_at,p.last_outcome,p.revision::text,p.enabled,p.cron,p.policy,p.reclaim_blocks,
	COALESCE(r.status,''),COALESCE(r.failure,''),COALESCE(r.expiry_job_id::text,''),COALESCE(r.collection_job_id::text,'')
	FROM backup_retention_policies p LEFT JOIN LATERAL (
		SELECT status,failure,expiry_job_id,collection_job_id FROM backup_retention_policy_runs WHERE policy_id=p.id
		ORDER BY scheduled_at DESC LIMIT 1
	) r ON true`

func scanBackupRetentionPolicy(row pgx.Row) (BackupRetentionPolicy, error) {
	var policy BackupRetentionPolicy
	err := row.Scan(&policy.ID, &policy.NextRunAt, &policy.LastOutcome, &policy.Revision, &policy.Enabled, &policy.Cron, &policy.Policy,
		&policy.ReclaimBlocks, &policy.LastRunStatus, &policy.LastError, &policy.LastExpiryJobID, &policy.LastReclaimID)
	return policy, err
}

func (s *Service) BackupRetentionPolicies(ctx context.Context, organization, host, repository string) ([]BackupRetentionPolicy, error) {
	if !agent.ValidID(host) || !backup.ValidID(repository) {
		return nil, ErrInvalid
	}
	var policies []BackupRetentionPolicy
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, organization, host); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, backupRetentionPolicySelect+
			" WHERE p.organization_id=$1 AND p.host_id=$2 AND p.repository_id=$3 ORDER BY p.vm_id NULLS FIRST", organization, host, repository)
		if err != nil {
			return err
		}
		policies, err = pgx.AppendRows(make([]BackupRetentionPolicy, 0), rows, func(row pgx.CollectableRow) (BackupRetentionPolicy, error) {
			return scanBackupRetentionPolicy(row)
		})
		return err
	})
	return policies, err
}

func (s *Service) SaveBackupRetentionPolicy(ctx context.Context, actor auth.User, host, repository string, input BackupRetentionPolicyInput) (BackupRetentionPolicy, error) {
	input.Cron = strings.Join(strings.Fields(input.Cron), " ")
	schedule, err := parseBackupCron(input.Cron)
	if err != nil || !agent.ValidID(host) || !backup.ValidID(repository) || !input.Policy.Valid() ||
		(input.Revision != "" && !agent.ValidID(input.Revision)) {
		return BackupRetentionPolicy{}, ErrInvalid
	}
	if !actor.Can(RetainBackupsPermission) {
		return BackupRetentionPolicy{}, agent.VMError{Code: "backup_retention_permission"}
	}
	var saved BackupRetentionPolicy
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, actor.OrganizationID, host); err != nil {
			return err
		}
		if err := lockRetentionRepository(ctx, tx, host, repository); err != nil {
			return err
		}
		var current, id string
		var now time.Time
		scope := input.Policy.VMID
		err := tx.QueryRow(ctx, `SELECT id::text,revision::text,now() FROM backup_retention_policies
			WHERE organization_id=$1 AND host_id=$2 AND repository_id=$3
			AND vm_id IS NOT DISTINCT FROM NULLIF($4,'')::uuid FOR UPDATE`, actor.OrganizationID, host, repository, scope).Scan(&id, &current, &now)
		if errors.Is(err, pgx.ErrNoRows) {
			if err := tx.QueryRow(ctx, "SELECT now()").Scan(&now); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if current != input.Revision {
			return ErrConflict
		}
		if input.Enabled {
			var overlaps bool
			err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM backup_retention_policies
				WHERE organization_id=$1 AND host_id=$2 AND repository_id=$3 AND enabled
				AND id IS DISTINCT FROM NULLIF($4,'')::uuid AND (vm_id IS NULL OR $5=''))`,
				actor.OrganizationID, host, repository, id, scope).Scan(&overlaps)
			if err != nil {
				return err
			}
			if overlaps {
				return ErrBackupRetentionScope
			}
		}
		next := schedule.Next(now.UTC())
		if next.IsZero() {
			return ErrInvalid
		}
		err = tx.QueryRow(ctx, `INSERT INTO backup_retention_policies
			(organization_id,host_id,repository_id,vm_id,actor_id,enabled,cron,policy,reclaim_blocks,next_run_at)
			VALUES ($1,$2,$3,NULLIF($4,'')::uuid,$5,$6,$7,$8,$9,$10)
			ON CONFLICT (organization_id,host_id,repository_id,vm_id) DO UPDATE SET
			actor_id=excluded.actor_id,enabled=excluded.enabled,cron=excluded.cron,policy=excluded.policy,reclaim_blocks=excluded.reclaim_blocks,
			next_run_at=excluded.next_run_at,available_at=now(),revision=gen_random_uuid(),lease_token=NULL,lease_until=NULL,last_outcome=''
			RETURNING id::text`, actor.OrganizationID, host, repository, scope, actor.ID, input.Enabled, input.Cron,
			input.Policy, input.ReclaimBlocks, next).Scan(&id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,'backup.retention.policy.save','confirmed')`, actor.OrganizationID, actor.ID, id); err != nil {
			return err
		}
		saved, err = scanBackupRetentionPolicy(tx.QueryRow(ctx, backupRetentionPolicySelect+" WHERE p.id=$1", id))
		return err
	})
	return saved, err
}

func lockRetentionRepository(ctx context.Context, tx pgx.Tx, host, repository string) error {
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('bbh-retention:'||$1||':'||$2,0))", host, repository)
	return err
}
