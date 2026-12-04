package jobs

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
)

var ErrFilesystemSnapshotPermission = errors.New("filesystem snapshot privileges are required")

type FilesystemSnapshotPlanInput struct {
	Revision string `json:"revision,omitempty"`
	Enabled  bool   `json:"enabled"`
	Cron     string `json:"cron"`
	Keep     int    `json:"keep"`
}

type FilesystemSnapshotPlan struct {
	ID             string     `json:"id"`
	VMID           string     `json:"vmId"`
	VMName         string     `json:"vmName,omitempty"`
	NextRunAt      time.Time  `json:"nextRunAt"`
	LastOutcome    string     `json:"lastOutcome,omitempty"`
	LastJobID      string     `json:"lastJobId,omitempty"`
	LastRunStatus  string     `json:"lastRunStatus,omitempty"`
	LastRunError   string     `json:"lastRunError,omitempty"`
	LastSnapshotAt *time.Time `json:"lastSnapshotAt,omitempty"`
	FilesystemSnapshotPlanInput
}

const filesystemSnapshotPlanSelect = `SELECT p.id::text,p.vm_id::text,COALESCE(r.observed_state->>'name',''),p.revision::text,p.enabled,p.cron,p.keep_count,
	p.next_run_at,p.last_outcome,COALESCE(j.id::text,''),COALESCE(j.status,''),COALESCE(j.error_code,''),(
		SELECT max(previous.finished_at) FROM jobs previous
		WHERE previous.kind='vm.filesystem.snapshot' AND previous.status='completed'
			AND previous.organization_id=p.organization_id AND previous.request->>'planId'=p.id::text)
	FROM filesystem_snapshot_plans p
	LEFT JOIN host_resources r ON r.host_id=p.host_id AND r.kind='vm' AND r.external_id=p.vm_id::text
	LEFT JOIN jobs j ON j.id=p.last_job_id AND j.organization_id=p.organization_id`

func scanFilesystemSnapshotPlan(row pgx.CollectableRow) (FilesystemSnapshotPlan, error) {
	var plan FilesystemSnapshotPlan
	err := row.Scan(&plan.ID, &plan.VMID, &plan.VMName, &plan.Revision, &plan.Enabled, &plan.Cron, &plan.Keep,
		&plan.NextRunAt, &plan.LastOutcome, &plan.LastJobID, &plan.LastRunStatus, &plan.LastRunError, &plan.LastSnapshotAt)
	return plan, err
}

func (s *Service) FilesystemSnapshotPlans(ctx context.Context, org, host string) ([]FilesystemSnapshotPlan, error) {
	if !agent.ValidID(host) {
		return nil, ErrInvalid
	}
	var plans []FilesystemSnapshotPlan
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, org, host); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, filesystemSnapshotPlanSelect+" WHERE p.organization_id=$1 AND p.host_id=$2 ORDER BY p.vm_id", org, host)
		if err != nil {
			return err
		}
		plans, err = pgx.AppendRows(make([]FilesystemSnapshotPlan, 0), rows, scanFilesystemSnapshotPlan)
		return err
	})
	return plans, err
}

func (s *Service) SaveFilesystemSnapshotPlan(ctx context.Context, actor auth.User, host, vm string, input FilesystemSnapshotPlanInput) (FilesystemSnapshotPlan, error) {
	if !agent.ValidID(host) || !agent.ValidID(vm) || (input.Revision != "" && !agent.ValidID(input.Revision)) || input.Keep < 1 {
		return FilesystemSnapshotPlan{}, ErrInvalid
	}
	input.Cron = strings.Join(strings.Fields(input.Cron), " ")
	schedule, err := parseBackupCron(input.Cron)
	if err != nil {
		return FilesystemSnapshotPlan{}, err
	}
	var plan FilesystemSnapshotPlan
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, actor.OrganizationID, host); err != nil {
			return err
		}
		allowed, err := filesystemSnapshotAuthorized(ctx, tx, actor.OrganizationID, actor.ID, CreateBackupPermission)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrFilesystemSnapshotPermission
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
			var present bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM host_resources
				WHERE host_id=$1 AND kind='vm' AND external_id=$2 AND present)`, host, vm).Scan(&present); err != nil {
				return err
			}
			if !present {
				return ErrNotFound
			}
			err = tx.QueryRow(ctx, `INSERT INTO filesystem_snapshot_plans
				(organization_id,host_id,vm_id,actor_id,enabled,cron,keep_count,next_run_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
				ON CONFLICT (organization_id,host_id,vm_id) DO NOTHING RETURNING id::text`,
				actor.OrganizationID, host, vm, actor.ID, input.Enabled, input.Cron, input.Keep, next).Scan(&id)
		} else {
			err = tx.QueryRow(ctx, `UPDATE filesystem_snapshot_plans SET actor_id=$4,enabled=$5,cron=$6,keep_count=$7,
				next_run_at=CASE WHEN cron<>$6 OR (NOT enabled AND $5) THEN $8 ELSE next_run_at END,
				available_at=now(),revision=gen_random_uuid()
				WHERE organization_id=$1 AND host_id=$2 AND vm_id=$3 AND revision=$9 RETURNING id::text`,
				actor.OrganizationID, host, vm, actor.ID, input.Enabled, input.Cron, input.Keep, next, input.Revision).Scan(&id)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		outcome := "paused"
		if input.Enabled {
			outcome = "enabled"
		}
		if _, err := tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,'snapshot.plan',$4)`, actor.OrganizationID, actor.ID, id, outcome); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, filesystemSnapshotPlanSelect+" WHERE p.id=$1", id)
		if err != nil {
			return err
		}
		plan, err = pgx.CollectExactlyOneRow(rows, scanFilesystemSnapshotPlan)
		return err
	})
	return plan, err
}

func filesystemSnapshotAuthorized(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, org, user, permission string) (bool, error) {
	var allowed bool
	err := db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users u
		JOIN role_assignments ra ON ra.user_id=u.id AND ra.scope_kind='organization' AND ra.scope_id=u.organization_id
		JOIN role_permissions rp ON rp.role_id=ra.role_id
		WHERE u.id=$2 AND u.organization_id=$1 AND u.disabled_at IS NULL AND rp.permission_id=$3)`,
		org, user, permission).Scan(&allowed)
	return allowed, err
}
