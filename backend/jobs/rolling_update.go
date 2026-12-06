package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/update-engine"
)

const RollingUpdate = "update.cluster"

var (
	ErrRollingUpdateActive      = errors.New("cluster rollout holds the host")
	ErrRollingUpdateUnavailable = errors.New("cluster rollout worker is unavailable")
	errRollingUpdateQueued      = errors.New("the next cluster update step is queued")
)

type RollingUpdateApproval struct {
	ID             string `json:"id"`
	ClusterID      string `json:"clusterId"`
	ManifestID     string `json:"manifestId"`
	Channel        string `json:"channel"`
	Revision       string `json:"revision"`
	ApproveReboots bool   `json:"approveReboots"`
}

func (input RollingUpdateApproval) Valid() bool {
	return agent.ValidID(input.ID) && agent.ValidID(input.ClusterID) && update.ValidID(input.ManifestID) &&
		update.ValidChannel(input.Channel) && update.ValidID(input.Revision) && input.ApproveReboots
}

type RollingUpdateHost struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	NodeID        string `json:"nodeId"`
	Version       string `json:"version"`
	TargetVersion string `json:"targetVersion"`
	PreparationID string `json:"preparationId"`
	PlanID        string `json:"planId"`
}

type RollingUpdatePlan struct {
	ClusterID  string              `json:"clusterId"`
	Cluster    string              `json:"cluster"`
	ManifestID string              `json:"manifestId"`
	Channel    string              `json:"channel"`
	Members    []string            `json:"members"`
	Hosts      []RollingUpdateHost `json:"hosts"`
}

func (plan RollingUpdatePlan) Revision() string {
	body, _ := json.Marshal(plan)
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func (plan RollingUpdatePlan) valid(input RollingUpdateApproval) bool {
	if plan.ClusterID != input.ClusterID || plan.ManifestID != input.ManifestID || plan.Channel != input.Channel ||
		plan.Cluster == "" || len(plan.Members) < 2 || len(plan.Hosts) == 0 || !slices.IsSorted(plan.Members) ||
		plan.Revision() != input.Revision {
		return false
	}
	members := make(map[string]bool, len(plan.Members))
	for _, id := range plan.Members {
		if !agent.ValidID(id) || members[id] {
			return false
		}
		members[id] = true
	}
	for _, host := range plan.Hosts {
		if !members[host.ID] || host.Name == "" || !agent.ValidID(host.NodeID) || !agent.ValidID(host.PreparationID) ||
			!update.ValidID(host.PlanID) || !update.ValidVersion(host.Version) || !update.ValidVersion(host.TargetVersion) ||
			host.TargetVersion != plan.Hosts[0].TargetVersion {
			return false
		}
		delete(members, host.ID)
	}
	return true
}

type RollingUpdateRequest struct {
	Approval RollingUpdateApproval `json:"approval"`
	Plan     RollingUpdatePlan     `json:"plan"`
}

type RollingUpdateCheck struct {
	ID       string   `json:"id"`
	Code     string   `json:"code,omitempty"`
	Affected []string `json:"affected,omitempty"`
}

type RollingHostInspection struct {
	Boot               update.BootNodeObservation
	EvacuationRevision string
	Workloads          []EvacuationVM
	Checks             []RollingUpdateCheck
}

type RollingHealth struct {
	State  string
	Checks []RollingUpdateCheck
}

type RollingUpdateOperations struct {
	Inspect func(context.Context, string, RollingUpdatePlan, RollingUpdateHost, string, string) (RollingHostInspection, error)
	Health  func(context.Context, string, BootUpdateHealthTarget) RollingHealth
}

type rollingHostResult struct {
	ID              string               `json:"id"`
	Phase           string               `json:"phase"`
	PauseID         string               `json:"pauseId,omitempty"`
	PauseFrom       string               `json:"pauseFrom,omitempty"`
	ResumeID        string               `json:"resumeId,omitempty"`
	EvacuationJobID string               `json:"evacuationJobId,omitempty"`
	ScheduleJobID   string               `json:"scheduleJobId,omitempty"`
	RebootJobID     string               `json:"rebootJobId,omitempty"`
	HealthDeadline  *time.Time           `json:"healthDeadline,omitempty"`
	Checks          []RollingUpdateCheck `json:"checks,omitempty"`
}

type rollingUpdateResult struct {
	Hosts []rollingHostResult `json:"hosts"`
}

func (s *Service) RollingUpdates(ctx context.Context, org string) ([]Job, error) {
	return s.list(ctx, org, RollingUpdate)
}

func (s *Service) ReplayRollingUpdate(ctx context.Context, actor auth.User, input RollingUpdateApproval) (Job, error) {
	return replayRollingUpdate(ctx, s.db, actor, input)
}

func replayRollingUpdate(ctx context.Context, reader evacuationPermissionReader, actor auth.User, input RollingUpdateApproval) (Job, error) {
	var job Job
	err := reader.QueryRow(ctx, "SELECT "+columns+" FROM jobs WHERE organization_id=$1 AND id=$2",
		actor.OrganizationID, input.ID).Scan(job.destinations()...)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	if err != nil {
		return Job{}, err
	}
	var saved RollingUpdateRequest
	if job.Kind != RollingUpdate || job.ActorID != actor.ID || json.Unmarshal(job.Request, &saved) != nil || saved.Approval != input {
		return Job{}, ErrConflict
	}
	return job, nil
}

func (s *Service) SubmitRollingUpdate(ctx context.Context, actor auth.User, input RollingUpdateRequest) (Job, error) {
	if s.rollingUpdate.Inspect == nil || s.rollingUpdate.Health == nil || s.evacuation.Placement == nil ||
		s.liveMigration == nil || s.controlBootUpdate == nil {
		return Job{}, ErrRollingUpdateUnavailable
	}
	if !input.Approval.Valid() || !input.Plan.valid(input.Approval) {
		return Job{}, ErrInvalid
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		job = Job{ID: input.Approval.ID, ActorID: actor.ID, OrganizationID: actor.OrganizationID}
		if err := verifyRollingActor(ctx, tx, job); err != nil {
			return err
		}
		members, err := rollingMembers(ctx, tx, job.OrganizationID, input.Approval.ClusterID, true)
		if err != nil {
			return err
		}
		if !slices.Equal(members, input.Plan.Members) {
			return agent.VMError{Code: "rolling_update_plan_changed"}
		}
		if existing, err := replayRollingUpdate(ctx, tx, actor, input.Approval); !errors.Is(err, ErrNotFound) {
			job = existing
			return err
		}
		for _, host := range members {
			var pending bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM jobs WHERE organization_id=$1 AND host_id=$2
				AND kind=ANY($3::text[]) AND status IN ('queued','running','retrying','recovery_required'))`,
				job.OrganizationID, host, []string{EvacuateHost, RestartHost, BootUpdate}).Scan(&pending); err != nil {
				return err
			}
			if pending {
				return ErrRollingUpdateActive
			}
		}
		job, _, err = enqueue(ctx, tx, actor, "", input.Approval.ID, RollingUpdate, input)
		var conflict *pgconn.PgError
		if errors.As(err, &conflict) && conflict.ConstraintName == "jobs_active_rolling_update" {
			return ErrRollingUpdateActive
		}
		return err
	})
	return job, err
}

func rollingMembers(ctx context.Context, reader interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, org, clusterID string, lock bool) ([]string, error) {
	query := "SELECT id::text FROM host_connections WHERE organization_id=$1 AND cluster_id=$2 ORDER BY id"
	if lock {
		query += " FOR UPDATE"
	}
	rows, err := reader.Query(ctx, query, org, clusterID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func verifyRollingActor(ctx context.Context, reader evacuationPermissionReader, job Job) error {
	var allowed bool
	err := reader.QueryRow(ctx, `SELECT count(DISTINCT rp.permission_id)=2 FROM users u
		JOIN role_assignments ra ON ra.user_id=u.id AND ra.scope_kind='organization' AND ra.scope_id=u.organization_id
		JOIN role_permissions rp ON rp.role_id=ra.role_id AND rp.permission_id IN ('updates.manage','vms.migrate.live')
		WHERE u.id=$1 AND u.organization_id=$2 AND u.disabled_at IS NULL`, job.ActorID, job.OrganizationID).Scan(&allowed)
	if err != nil {
		return err
	}
	if !allowed {
		return agent.VMError{Code: "rolling_update_access_revoked"}
	}
	return nil
}

// All callers serialize with rollout approval under the host row lock.
func guardRollingUpdate(ctx context.Context, tx pgx.Tx, org, host, owner string) error {
	var locked bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM jobs WHERE organization_id=$1 AND kind=$2
		AND status IN ('queued','running','retrying') AND id::text<>$4 AND (request #> '{plan,members}') ? $3)`,
		org, RollingUpdate, host, owner).Scan(&locked)
	if err != nil {
		return err
	}
	if locked {
		return ErrRollingUpdateActive
	}
	return nil
}

func verifyRollingChild(ctx context.Context, reader evacuationPermissionReader, child Job, parentID string) error {
	if parentID == "" {
		return nil
	}
	var active bool
	err := reader.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM jobs WHERE id=$1 AND organization_id=$2 AND actor_id=$3
		AND kind=$4 AND status IN ('queued','running','retrying') AND (request #> '{plan,members}') ? $5
		AND EXISTS (SELECT 1 FROM jsonb_array_elements(result->'hosts') step WHERE step->>'id'=$5
		AND ($6=step->>'evacuationJobId' OR $6=step->>'scheduleJobId' OR $6=step->>'rebootJobId')))`,
		parentID, child.OrganizationID, child.ActorID, RollingUpdate, child.HostID, child.ID).Scan(&active)
	if err != nil {
		return err
	}
	if !active {
		return agent.VMError{Code: "rolling_update_stopped"}
	}
	return verifyRollingActor(ctx, reader, child)
}

func rollingUpdateFailure(err error) (string, bool) {
	var rejected agent.VMError
	switch {
	case errors.As(err, &rejected):
		return rejected.Code, false
	case errors.Is(err, ErrConflict), errors.Is(err, cluster.ErrHostPlacementChanged), errors.Is(err, ErrNotFound):
		return "rolling_update_plan_changed", false
	case errors.Is(err, ErrRollingUpdateActive), errors.Is(err, ErrEvacuationActive):
		return "rolling_update_conflict", false
	default:
		return "rolling_update_unconfirmed", true
	}
}
