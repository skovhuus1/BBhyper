package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
)

const EvacuateHost = "host.evacuate"

var (
	ErrEvacuationActive      = errors.New("the host already has an active evacuation")
	ErrEvacuationUnavailable = errors.New("the host evacuation worker is not configured")
	errEvacuationScheduled   = errors.New("the next evacuation step is scheduled")
	errEvacuationLeaseLost   = errors.New("the evacuation job lease is no longer held")
)

type HostEvacuationOperations struct {
	Placement func(context.Context, string, string, *cluster.HostPlacementChange) (cluster.HostPlacement, error)
	Inspect   func(context.Context, string, string, string, string, string) (LiveMigrationRequest, string, error)
	Remaining func(context.Context, string, string) ([]EvacuationBlocker, error)
}

type HostEvacuationSubmission struct {
	ID                string `json:"id"`
	PreviewRevision   string `json:"previewRevision"`
	PlacementRevision string `json:"placementRevision"`
}

func (input HostEvacuationSubmission) Valid() bool {
	return (cluster.HostPlacementChange{ID: input.ID, Revision: input.PlacementRevision}).Valid() &&
		compute.ValidMediaDigest(input.PreviewRevision)
}

type EvacuationVM struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Revision     string   `json:"revision"`
	Destinations []string `json:"destinations"`
}

type HostEvacuationRequest struct {
	HostEvacuationSubmission
	VMs             []EvacuationVM `json:"vms"`
	RollingUpdateID string         `json:"rollingUpdateId,omitempty"`
}

func (input HostEvacuationRequest) valid(host string) bool {
	if !input.Valid() || !agent.ValidID(host) || len(input.VMs) == 0 {
		return false
	}
	seen := make(map[string]bool, len(input.VMs))
	for _, vm := range input.VMs {
		if !agent.ValidID(vm.ID) || seen[vm.ID] || vm.Name == "" || !compute.ValidMediaDigest(vm.Revision) || len(vm.Destinations) == 0 {
			return false
		}
		seen[vm.ID] = true
		for _, target := range vm.Destinations {
			if !agent.ValidID(target) || target == host {
				return false
			}
		}
	}
	return true
}

type EvacuationBlocker struct {
	Name string `json:"name,omitempty"`
	Code string `json:"code"`
}

type evacuationMove struct {
	VMID        string `json:"vmId"`
	JobID       string `json:"jobId,omitempty"`
	Destination string `json:"destinationHostId,omitempty"`
	State       string `json:"state"`
	Code        string `json:"code,omitempty"`
}

type evacuationProgress struct {
	PlacementRevision string              `json:"placementRevision"`
	Moves             []evacuationMove    `json:"moves"`
	Blockers          []EvacuationBlocker `json:"blockers,omitempty"`
	Candidate         int                 `json:"candidate,omitempty"`
	CandidateCode     string              `json:"candidateCode,omitempty"`
}

func (s *Service) ReplayHostEvacuation(ctx context.Context, actor auth.User, host string, input HostEvacuationSubmission) (Job, error) {
	var job Job
	err := s.db.QueryRow(ctx, "SELECT "+columns+" FROM jobs WHERE organization_id=$1 AND id=$2",
		actor.OrganizationID, input.ID).Scan(job.destinations()...)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	if err != nil {
		return Job{}, err
	}
	var saved HostEvacuationRequest
	if job.Kind != EvacuateHost || job.HostID != host || job.ActorID != actor.ID ||
		json.Unmarshal(job.Request, &saved) != nil || saved.HostEvacuationSubmission != input {
		return Job{}, ErrConflict
	}
	return job, nil
}

func (s *Service) SubmitHostEvacuation(ctx context.Context, actor auth.User, host string, request HostEvacuationRequest) (Job, error) {
	if s.evacuation.Placement == nil || s.evacuation.Inspect == nil || s.evacuation.Remaining == nil || s.liveMigration == nil {
		return Job{}, ErrEvacuationUnavailable
	}
	if !request.valid(host) {
		return Job{}, ErrInvalid
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := lockEvacuationHost(ctx, tx, actor.OrganizationID, host); err != nil {
			return err
		}
		if err := guardRollingUpdate(ctx, tx, actor.OrganizationID, host, ""); err != nil {
			return err
		}
		pending, err := activeHostEvacuation(ctx, tx, host, request.ID)
		if err != nil {
			return err
		}
		if pending {
			return ErrEvacuationActive
		}
		job, _, err = enqueue(ctx, tx, actor, host, request.ID, EvacuateHost, request)
		var conflict *pgconn.PgError
		if errors.As(err, &conflict) && conflict.ConstraintName == "jobs_active_host_evacuation" {
			return ErrEvacuationActive
		}
		return err
	})
	return job, err
}

func lockEvacuationHost(ctx context.Context, tx pgx.Tx, org, host string) (string, error) {
	var node string
	err := tx.QueryRow(ctx, "SELECT COALESCE(agent_id::text,'') FROM host_connections WHERE id=$1 AND organization_id=$2 FOR UPDATE",
		host, org).Scan(&node)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return node, err
}

func activeHostEvacuation(ctx context.Context, tx pgx.Tx, host, except string) (bool, error) {
	var pending bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM jobs parent WHERE parent.host_id=$1 AND parent.kind=$2 AND parent.id::text<>$4
		AND (parent.status IN ('queued','running','retrying') OR (parent.status IN ('failed','recovery_required') AND EXISTS (
			SELECT 1 FROM jobs child WHERE child.id=(parent.result #>> '{moves,-1,jobId}')::uuid
			AND child.host_id=parent.host_id AND child.organization_id=parent.organization_id AND child.kind=$3
			AND child.status IN ('queued','running','retrying','recovery_required')
		))))`, host, EvacuateHost, LiveMigrateVM, except).Scan(&pending)
	return pending, err
}

// Holding the same host lock as submission prevents a resume request from
// slipping between the absence check and the creation of a new evacuation.
func (s *Service) ResumeHostPlacement(ctx context.Context, org, host string, resume func(string) error) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		node, err := lockEvacuationHost(ctx, tx, org, host)
		if err != nil {
			return err
		}
		if err := guardRollingUpdate(ctx, tx, org, host, ""); err != nil {
			return err
		}
		pending, err := activeHostEvacuation(ctx, tx, host, "")
		if err != nil {
			return err
		}
		if pending {
			return ErrEvacuationActive
		}
		return resume(node)
	})
}

func (s *Service) runHostEvacuation(ctx context.Context, job Job, lease string) (evacuationProgress, error) {
	work, cancel := context.WithTimeout(ctx, 44*time.Second)
	defer cancel()
	progress := evacuationProgress{Moves: make([]evacuationMove, 0)}
	var input HostEvacuationRequest
	if json.Unmarshal(job.Request, &input) != nil || input.ID != job.ID || !input.valid(job.HostID) ||
		(len(job.Result) != 0 && json.Unmarshal(job.Result, &progress) != nil) || len(progress.Moves) > len(input.VMs) {
		return progress, agent.VMError{Code: "evacuation_unconfirmed"}
	}
	if s.evacuation.Placement == nil || s.evacuation.Inspect == nil || s.evacuation.Remaining == nil || s.liveMigration == nil {
		return progress, agent.VMError{Code: "evacuation_unavailable"}
	}
	if err := verifyRollingChild(work, s.db, job, input.RollingUpdateID); err != nil {
		return progress, err
	}
	var current *evacuationMove
	if len(progress.Moves) > 0 && progress.Moves[len(progress.Moves)-1].State == "moving" {
		current = &progress.Moves[len(progress.Moves)-1]
	}
	if current != nil {
		pending, err := s.readEvacuationMove(work, job, current)
		if err != nil {
			return progress, err
		}
		if pending {
			return progress, s.saveEvacuationTurn(work, job, lease, progress, nil)
		}
		if current.State != "completed" {
			return progress, agent.VMError{Code: "evacuation_migration_failed"}
		}
		// Record a completed child before checking or attempting the next VM.
		return progress, s.saveEvacuationTurn(work, job, lease, progress, nil)
	}
	if err := verifyEvacuationActor(work, s.db, job); err != nil {
		return progress, err
	}
	placement, err := s.evacuationPlacement(work, job, input, progress.PlacementRevision)
	if err != nil {
		return progress, err
	}
	if progress.PlacementRevision == "" {
		progress.PlacementRevision = placement.Revision
		return progress, s.saveEvacuationTurn(work, job, lease, progress, nil)
	}
	if len(progress.Moves) == len(input.VMs) {
		progress.Blockers, err = s.evacuation.Remaining(work, job.OrganizationID, job.HostID)
		if err != nil {
			return progress, agent.VMError{Code: "evacuation_inventory_unavailable"}
		}
		pending, err := s.evacuationPendingWorkloads(work, job)
		if err != nil {
			return progress, err
		}
		if pending {
			progress.Blockers = append(progress.Blockers, EvacuationBlocker{Code: "evacuation_guest_jobs_pending"})
		}
		if len(progress.Blockers) != 0 {
			return progress, agent.VMError{Code: "evacuation_workloads_remaining"}
		}
		return progress, nil
	}

	vm := input.VMs[len(progress.Moves)]
	if progress.Candidate < 0 || progress.Candidate >= len(vm.Destinations) {
		return progress, agent.VMError{Code: "evacuation_unconfirmed"}
	}
	target := vm.Destinations[progress.Candidate]
	childID := compute.NewID()
	request, code, err := s.evacuation.Inspect(work, job.OrganizationID, job.HostID, vm.ID, target, childID)
	if err != nil {
		return progress, err
	}
	if code != "" {
		progress.Candidate++
		if progress.CandidateCode == "" {
			progress.CandidateCode = code
		}
		if progress.Candidate == len(vm.Destinations) {
			progress.Moves = append(progress.Moves, evacuationMove{VMID: vm.ID, State: "blocked", Code: progress.CandidateCode})
			progress.Candidate, progress.CandidateCode = 0, ""
		}
		return progress, s.saveEvacuationTurn(work, job, lease, progress, nil)
	}
	if !request.Valid() || !request.Network.Valid() || !request.CPU.Valid() || request.Preparation.Handoff.ID != childID ||
		request.Preparation.Handoff.Previous.VM.ID != vm.ID {
		return progress, agent.VMError{Code: "evacuation_unconfirmed"}
	}
	if request.Preparation.DefinitionRevision != vm.Revision {
		return progress, agent.VMError{Code: "evacuation_review_changed"}
	}
	if _, err := s.evacuationPlacement(work, job, input, progress.PlacementRevision); err != nil {
		return progress, err
	}
	progress.Moves = append(progress.Moves, evacuationMove{VMID: vm.ID, JobID: childID, Destination: target, State: "moving"})
	progress.Candidate, progress.CandidateCode = 0, ""
	err = s.saveEvacuationTurn(work, job, lease, progress, &queuedLiveMigration{
		LiveMigrationRequest: request, VMID: vm.ID, DestinationHostID: target,
	})
	if !errors.Is(err, errEvacuationScheduled) {
		progress.Moves = progress.Moves[:len(progress.Moves)-1]
	}
	return progress, err
}

func (s *Service) evacuationPendingWorkloads(ctx context.Context, job Job) (bool, error) {
	var pending bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM jobs WHERE organization_id=$1
		AND status IN ('queued','running','retrying','recovery_required')
		AND ((host_id=$2::uuid AND kind=ANY($3::text[])) OR
			(kind=$4 AND request->>'destinationHostId'=$2::text)))`, job.OrganizationID, job.HostID,
		[]string{CreateVM, CreateVMWithMedia, ImportVM, RestoreBackup, FinishInstallation, PowerVM,
			FilesystemSnapshotRestore, ChangeContainer, LiveMigrateVM}, LiveMigrateVM).Scan(&pending)
	return pending, err
}

func (s *Service) evacuationPlacement(ctx context.Context, job Job, input HostEvacuationRequest, revision string) (cluster.HostPlacement, error) {
	state, err := s.evacuation.Placement(ctx, job.OrganizationID, job.HostID, nil)
	if err != nil {
		return state, err
	}
	if revision != "" {
		if !state.Paused || state.Revision != revision {
			return state, cluster.ErrHostPlacementChanged
		}
		return state, nil
	}
	if state.Revision == input.ID && state.Paused {
		return state, nil
	}
	if state.Revision != input.PlacementRevision {
		return state, cluster.ErrHostPlacementChanged
	}
	if state.Paused {
		return state, nil
	}
	return s.evacuation.Placement(ctx, job.OrganizationID, job.HostID, &cluster.HostPlacementChange{
		ID: input.ID, Revision: input.PlacementRevision, Paused: true,
	})
}

func (s *Service) readEvacuationMove(ctx context.Context, job Job, move *evacuationMove) (bool, error) {
	var status, code string
	err := s.db.QueryRow(ctx, `SELECT status,error_code FROM jobs WHERE id=$1 AND organization_id=$2
		AND actor_id=$3 AND host_id=$4 AND kind=$5 AND request->>'vmId'=$6 AND request->>'destinationHostId'=$7`,
		move.JobID, job.OrganizationID, job.ActorID, job.HostID, LiveMigrateVM, move.VMID, move.Destination).Scan(&status, &code)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, agent.VMError{Code: "evacuation_unconfirmed"}
	}
	if err != nil {
		return false, err
	}
	if slices.Contains([]string{"queued", "running", "retrying"}, status) {
		return true, nil
	}
	move.State, move.Code = status, code
	return false, nil
}

type evacuationPermissionReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func verifyEvacuationActor(ctx context.Context, reader evacuationPermissionReader, job Job) error {
	var allowed bool
	err := reader.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users u
		JOIN role_assignments ra ON ra.user_id=u.id AND ra.scope_kind='organization' AND ra.scope_id=u.organization_id
		JOIN role_permissions rp ON rp.role_id=ra.role_id AND rp.permission_id='vms.migrate.live'
		WHERE u.id=$1 AND u.organization_id=$2 AND u.disabled_at IS NULL)`, job.ActorID, job.OrganizationID).Scan(&allowed)
	if err != nil {
		return err
	}
	if !allowed {
		return agent.VMError{Code: "evacuation_access_revoked"}
	}
	return nil
}

// A migration and the parent's reference to it are committed together.
// Losing the worker or the commit response cannot create a second child.
func (s *Service) saveEvacuationTurn(ctx context.Context, job Job, lease string, progress evacuationProgress, child *queuedLiveMigration) error {
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		changed, err := tx.Exec(ctx, `UPDATE jobs SET status='queued',result=$3,error_code='',
			attempts=greatest(attempts-1,0),available_at=clock_timestamp()+interval '2 seconds',lease_token=NULL,lease_until=NULL
			WHERE id=$1 AND lease_token=$2 AND status='running' AND lease_until>clock_timestamp() AND kind=$4`,
			job.ID, lease, progress, EvacuateHost)
		if err != nil {
			return err
		}
		if changed.RowsAffected() != 1 {
			return errEvacuationLeaseLost
		}
		if child == nil {
			return nil
		}
		if err := verifyEvacuationActor(ctx, tx, job); err != nil {
			return err
		}
		var input HostEvacuationRequest
		if err := json.Unmarshal(job.Request, &input); err != nil {
			return err
		}
		if err := verifyRollingChild(ctx, tx, job, input.RollingUpdateID); err != nil {
			return err
		}
		host, err := locateVM(ctx, tx, job.OrganizationID, job.HostID, child.VMID, "vmPower")
		if err != nil {
			return err
		}
		if err := checkLiveMigrationInventory(ctx, tx, job.OrganizationID, host, *child); err != nil {
			return err
		}
		actor := auth.User{ID: job.ActorID, OrganizationID: job.OrganizationID}
		_, err = enqueueVMChange(ctx, tx, actor, host, child.Preparation.Handoff.ID, child.VMID, LiveMigrateVM, *child)
		return err
	})
	if err != nil {
		return err
	}
	return errEvacuationScheduled
}

func hostEvacuationFailure(err error) (string, bool) {
	var blocked agent.VMError
	switch {
	case errors.As(err, &blocked):
		return blocked.Code, false
	case errors.Is(err, cluster.ErrHostPlacementChanged), errors.Is(err, cluster.ErrOwnershipConflict), errors.Is(err, ErrNotFound):
		return "evacuation_review_changed", false
	case errors.Is(err, ErrPowerBusy):
		return "vm_power_busy", false
	case errors.Is(err, cluster.ErrHostPlacementUnconfirmed):
		return "host_placement_unconfirmed", false
	case errors.Is(err, cluster.ErrLiveMigrationAuthority):
		return "evacuation_unavailable", false
	default:
		return "evacuation_unconfirmed", true
	}
}
