package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/robfig/cron/v3"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backup-engine"
)

var ErrBackupPlanPermission = errors.New("backup plan privileges are required")
var validTag = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,62}$`)
var backupCronFields = regexp.MustCompile(`^[a-zA-Z0-9*?/,-]+(?: [a-zA-Z0-9*?/,-]+){4}$`)

type BackupPlanInput struct {
	SelectionTag             string                       `json:"selectionTag,omitempty"`
	Revision                 string                       `json:"revision,omitempty"`
	Enabled                  bool                         `json:"enabled"`
	Cron                     string                       `json:"cron"`
	CopyRepositoryID         string                       `json:"copyRepositoryId,omitempty"`
	CopyRepositoryIDs        []string                     `json:"copyRepositoryIds,omitempty"`
	RestoreCheckRepositoryID string                       `json:"restoreCheckRepositoryId,omitempty"`
	RestoreCheck             *backup.RestoreCheckSettings `json:"restoreCheck,omitempty"`
}

type BackupPlan struct {
	ID            string           `json:"id"`
	RepositoryID  string           `json:"repositoryId"`
	VMID          string           `json:"vmId"`
	NextRunAt     time.Time        `json:"nextRunAt"`
	LastOutcome   string           `json:"lastOutcome,omitempty"`
	LastRunStatus string           `json:"lastRunStatus,omitempty"`
	LastRunStep   string           `json:"lastRunStep,omitempty"`
	LastRunError  string           `json:"lastRunError,omitempty"`
	LastBackupAt  *time.Time       `json:"lastBackupAt,omitempty"`
	LastCopies    []BackupPlanCopy `json:"lastCopies,omitempty"`
	BackupPlanInput
}

type BackupPlanCopy struct {
	RepositoryID string `json:"repositoryId"`
	JobID        string `json:"jobId,omitempty"`
	Status       string `json:"status"`
	ErrorCode    string `json:"errorCode,omitempty"`
}

// A damaged stored schedule must pause its own plan instead of repeatedly
// rolling back the first due row and starving every plan behind it.
func nextStoredBackupRun(expression string, now time.Time) time.Time {
	schedule, err := parseBackupCron(expression)
	if err != nil {
		return time.Time{}
	}
	return schedule.Next(now.UTC())
}

func parseBackupCron(value string) (cron.Schedule, error) {
	if len(value) > 128 || !backupCronFields.MatchString(value) {
		return nil, ErrInvalid
	}
	schedule, err := cron.ParseStandard(value)
	if err != nil {
		return nil, ErrInvalid
	}
	return schedule, nil
}

const backupPlanSelect = `SELECT p.id::text,p.repository_id::text,p.vm_id::text,p.revision::text,p.enabled,p.cron,p.selection_tag,
	COALESCE(p.copy_repository_ids,array_remove(ARRAY[p.copy_repository_id],NULL))::text[],
	COALESCE(p.restore_check_repository_id::text,''),p.restore_check,p.next_run_at,p.last_outcome,COALESCE(r.status,''),CASE WHEN r.check_job_id IS NOT NULL THEN 'check'
		WHEN r.copy_job_id IS NOT NULL THEN 'copy' WHEN r.verify_job_id IS NOT NULL THEN 'verify' WHEN r.backup_job_id IS NOT NULL THEN 'backup' ELSE '' END,
	COALESCE(NULLIF(r.failure,''),j.error_code,''),(
		SELECT max(b.finished_at) FROM backup_plan_runs previous JOIN jobs b ON b.id=previous.backup_job_id
		WHERE previous.plan_id=p.id AND b.status='completed'),(
		SELECT jsonb_agg(jsonb_strip_nulls(jsonb_build_object(
			'repositoryId',c.repository_id,'jobId',c.job_id,
			'status',COALESCE(copy.status,CASE WHEN r.status='running' THEN 'waiting' ELSE 'skipped' END),
			'errorCode',NULLIF(copy.error_code,''))) ORDER BY c.position)
		FROM backup_plan_run_copies c LEFT JOIN jobs copy ON copy.id=c.job_id WHERE c.backup_job_id=r.backup_job_id)
	FROM backup_plans p
	LEFT JOIN LATERAL (SELECT * FROM backup_plan_runs WHERE plan_id=p.id ORDER BY created_at DESC,backup_job_id DESC LIMIT 1) r ON true
	LEFT JOIN jobs j ON j.id=COALESCE(r.check_job_id,r.copy_job_id,r.verify_job_id,r.backup_job_id)`

func scanBackupPlan(row pgx.CollectableRow) (BackupPlan, error) {
	var plan BackupPlan
	err := row.Scan(&plan.ID, &plan.RepositoryID, &plan.VMID, &plan.Revision, &plan.Enabled, &plan.Cron, &plan.SelectionTag,
		&plan.CopyRepositoryIDs, &plan.RestoreCheckRepositoryID, &plan.RestoreCheck,
		&plan.NextRunAt, &plan.LastOutcome, &plan.LastRunStatus, &plan.LastRunStep, &plan.LastRunError, &plan.LastBackupAt, &plan.LastCopies)
	if len(plan.CopyRepositoryIDs) == 1 {
		plan.CopyRepositoryID = plan.CopyRepositoryIDs[0]
	}
	return plan, err
}

func (s *Service) BackupPlans(ctx context.Context, org, host string) ([]BackupPlan, error) {
	if !agent.ValidID(host) {
		return nil, ErrInvalid
	}
	var plans []BackupPlan
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, org, host); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, backupPlanSelect+
			" WHERE p.organization_id=$1 AND p.host_id=$2 ORDER BY p.repository_id,p.vm_id", org, host)
		if err != nil {
			return err
		}
		plans, err = pgx.AppendRows(make([]BackupPlan, 0), rows, scanBackupPlan)
		return err
	})
	return plans, err
}

func normalizeBackupPlanDestinations(repository string, input *BackupPlanInput) bool {
	if input.CopyRepositoryID != "" {
		if input.CopyRepositoryIDs != nil && !slices.Equal(input.CopyRepositoryIDs, []string{input.CopyRepositoryID}) {
			return false
		}
		input.CopyRepositoryIDs = []string{input.CopyRepositoryID}
	}
	if input.CopyRepositoryIDs == nil {
		input.CopyRepositoryIDs = []string{}
	}
	seen := make(map[string]bool, len(input.CopyRepositoryIDs))
	for _, target := range input.CopyRepositoryIDs {
		if !backup.ValidID(target) || target == repository || seen[target] {
			return false
		}
		seen[target] = true
	}
	checkTarget := input.RestoreCheckRepositoryID
	return checkTarget == "" || (input.RestoreCheck != nil && (checkTarget == repository || seen[checkTarget]))
}

func (s *Service) SaveBackupPlan(ctx context.Context, actor auth.User, host, repository, vm string, input BackupPlanInput) (BackupPlan, error) {
	hasExplicitTargets := input.CopyRepositoryIDs != nil
	if !agent.ValidID(host) || !backup.ValidID(repository) || !agent.ValidID(vm) ||
		(input.SelectionTag != "" && !validTag.MatchString(input.SelectionTag)) || (input.Revision != "" && !agent.ValidID(input.Revision)) || (input.RestoreCheck != nil && !input.RestoreCheck.Valid()) ||
		!normalizeBackupPlanDestinations(repository, &input) {
		return BackupPlan{}, ErrInvalid
	}
	input.Cron = strings.Join(strings.Fields(input.Cron), " ")
	schedule, err := parseBackupCron(input.Cron)
	if err != nil {
		return BackupPlan{}, err
	}
	var plan BackupPlan
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, actor.OrganizationID, host); err != nil {
			return err
		}
		authorized, err := backupPlanAuthorized(ctx, tx, actor, input.Enabled && input.RestoreCheck != nil, input.Enabled && len(input.CopyRepositoryIDs) != 0)
		if err != nil {
			return err
		}
		if !authorized {
			return ErrBackupPlanPermission
		}
		var now time.Time
		if err := tx.QueryRow(ctx, "SELECT now()").Scan(&now); err != nil {
			return err
		}
		next := schedule.Next(now.UTC())
		if next.IsZero() {
			return ErrInvalid
		}
		var id string
		if input.Revision == "" {
			err = tx.QueryRow(ctx, `INSERT INTO backup_plans
				(organization_id,host_id,repository_id,vm_id,actor_id,enabled,cron,restore_check,next_run_at,
				copy_repository_id,copy_repository_ids,restore_check_repository_id)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,($10::text[]::uuid[])[1],$10::text[]::uuid[],NULLIF($11,'')::uuid)
				ON CONFLICT (organization_id,host_id,repository_id,vm_id) DO NOTHING RETURNING id::text`,
				actor.OrganizationID, host, repository, vm, actor.ID, input.Enabled, input.Cron, input.RestoreCheck, next,
				input.CopyRepositoryIDs, input.RestoreCheckRepositoryID).Scan(&id)
		} else {
			err = tx.QueryRow(ctx, `UPDATE backup_plans SET actor_id=$5,enabled=$6,cron=$7,restore_check=$8,
				copy_repository_id=($11::text[]::uuid[])[1],copy_repository_ids=$11::text[]::uuid[],restore_check_repository_id=NULLIF($12,'')::uuid,
				next_run_at=CASE WHEN cron<>$7 OR (NOT enabled AND $6) THEN $9 ELSE next_run_at END,
				available_at=now(),revision=gen_random_uuid()
				WHERE organization_id=$1 AND host_id=$2 AND repository_id=$3 AND vm_id=$4 AND revision=$10
				AND ($13 OR (COALESCE(cardinality(copy_repository_ids),0)<=1 AND restore_check_repository_id IS NULL))
				RETURNING id::text`,
				actor.OrganizationID, host, repository, vm, actor.ID, input.Enabled, input.Cron, input.RestoreCheck, next, input.Revision,
				input.CopyRepositoryIDs, input.RestoreCheckRepositoryID, hasExplicitTargets).Scan(&id)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "UPDATE backup_plans SET selection_tag=$2 WHERE id=$1", id, input.SelectionTag); err != nil {
			return err
		}
		action := "paused"
		if input.Enabled {
			action = "enabled"
		}
		if _, err := tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,'backup.plan',$4)`, actor.OrganizationID, actor.ID, id, action); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, backupPlanSelect+" WHERE p.id=$1", id)
		if err != nil {
			return err
		}
		plan, err = pgx.CollectExactlyOneRow(rows, scanBackupPlan)
		return err
	})
	return plan, err
}

func backupPlanAuthorized(ctx context.Context, tx pgx.Tx, actor auth.User, check, copyPoint bool) (bool, error) {
	var permissions []string
	err := tx.QueryRow(ctx, `SELECT ARRAY(SELECT rp.permission_id FROM users u
		JOIN role_assignments ra ON ra.user_id=u.id AND ra.scope_kind='organization' AND ra.scope_id=u.organization_id
		JOIN role_permissions rp ON rp.role_id=ra.role_id
		WHERE u.id=$1 AND u.organization_id=$2 AND u.disabled_at IS NULL)`, actor.ID, actor.OrganizationID).Scan(&permissions)
	return slices.Contains(permissions, CreateBackupPermission) && slices.Contains(permissions, VerifyBackupPermission) &&
		(!check || slices.Contains(permissions, CheckBackupPermission)) && (!copyPoint || slices.Contains(permissions, CopyBackupPermission)), err
}

type ProtectionSettings struct {
	Tags     []string `json:"tags"`
	Minutes  int      `json:"minutes"`
	Revision string   `json:"revision"`
}

func (s *Service) Protection(ctx context.Context, org, host string) (json.RawMessage, error) {
	if !agent.ValidID(host) {
		return nil, ErrInvalid
	}
	var data json.RawMessage
	err := s.db.QueryRow(ctx, `SELECT coalesce(jsonb_agg(to_jsonb(p)||jsonb_build_object(
 'tags',ARRAY(SELECT tag FROM vm_tags WHERE resource_id=v.id ORDER BY tag),
 'revision',coalesce(c.revision::text,''),'name',v.observed_state->>'name') ORDER BY p.vm_id),'[]')
 FROM vm_protection p JOIN host_resources v ON v.host_id=p.host_id AND v.kind='vm' AND v.external_id=p.vm_id
 LEFT JOIN vm_rpo c ON c.resource_id=v.id WHERE p.organization_id=$1 AND p.host_id=$2`, org, host).Scan(&data)
	return data, err
}
func (s *Service) SetProtection(ctx context.Context, actor auth.User, host, vm string, in ProtectionSettings) error {
	if !agent.ValidID(host) || !agent.ValidID(vm) || in.Minutes < 1 || in.Minutes > 525600 || len(in.Tags) > 32 {
		return ErrInvalid
	}
	for _, tag := range in.Tags {
		if !validTag.MatchString(tag) {
			return ErrInvalid
		}
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		allowed, err := backupPlanAuthorized(ctx, tx, actor, false, false)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrBackupPlanPermission
		}
		var id, rev string
		err = tx.QueryRow(ctx, `SELECT v.id::text FROM host_resources v JOIN host_connections h ON v.host_id=h.id WHERE h.organization_id=$1 AND h.id=$2 AND v.kind='vm' AND v.external_id=$3 AND v.present FOR UPDATE OF v`, actor.OrganizationID, host, vm).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if err = tx.QueryRow(ctx, "SELECT coalesce((SELECT revision::text FROM vm_rpo WHERE resource_id=$1),'')", id).Scan(&rev); err != nil {
			return err
		}
		if rev != in.Revision {
			return ErrConflict
		}
		if _, err = tx.Exec(ctx, "INSERT INTO vm_rpo(resource_id,minutes) VALUES($1,$2) ON CONFLICT(resource_id) DO UPDATE SET minutes=$2,revision=gen_random_uuid()", id, in.Minutes); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "DELETE FROM vm_tags WHERE resource_id=$1", id); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "INSERT INTO vm_tags SELECT $1::uuid,unnest($2::text[]) ON CONFLICT DO NOTHING", id, in.Tags); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs(organization_id,actor_id,subject_id,action,result) VALUES($1,$2,$3,'backup.protection','updated')`, actor.OrganizationID, actor.ID, id)
		return err
	})
}
