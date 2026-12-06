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
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/update-engine"
)

func (s *Service) runRollingUpdate(ctx context.Context, job Job, lease string) (rollingUpdateResult, error) {
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	var input RollingUpdateRequest
	var result rollingUpdateResult
	if json.Unmarshal(job.Request, &input) != nil || input.Approval.ID != job.ID ||
		!input.Approval.Valid() || !input.Plan.valid(input.Approval) ||
		(len(job.Result) != 0 && json.Unmarshal(job.Result, &result) != nil) || len(result.Hosts) > len(input.Plan.Hosts) {
		return result, agent.VMError{Code: "rolling_update_unconfirmed"}
	}
	if s.rollingUpdate.Inspect == nil || s.rollingUpdate.Health == nil || s.evacuation.Placement == nil {
		return result, agent.VMError{Code: "rolling_update_unavailable"}
	}
	index := len(result.Hosts)
	for i, host := range result.Hosts {
		if host.ID != input.Plan.Hosts[i].ID || (i < index-1 && host.Phase != "completed") {
			return result, agent.VMError{Code: "rolling_update_unconfirmed"}
		}
	}
	if index != 0 && result.Hosts[index-1].Phase != "completed" {
		index--
	}
	if index == len(input.Plan.Hosts) {
		return result, nil
	}
	if err := verifyRollingActor(work, s.db, job); err != nil {
		return result, err
	}
	members, err := rollingMembers(work, s.db, job.OrganizationID, input.Plan.ClusterID, false)
	if err != nil {
		return result, err
	}
	if !slices.Equal(members, input.Plan.Members) {
		return result, agent.VMError{Code: "rolling_update_plan_changed"}
	}
	host := input.Plan.Hosts[index]
	if index == len(result.Hosts) {
		result.Hosts = append(result.Hosts, rollingHostResult{ID: host.ID, Phase: "preflight"})
	}
	node := &result.Hosts[index]
	prior := *node
	parent := job
	parent.HostID = host.ID
	err = s.advanceRollingHost(work, parent, lease, input.Plan, host, result, node)
	// A DB failure during checkpointing must not record a reference to a child
	// or a phase that was never committed. Preserve check details on rejection.
	if err != nil && !errors.Is(err, errRollingUpdateQueued) && !errors.Is(err, errEvacuationLeaseLost) {
		if node.Phase != prior.Phase || node.EvacuationJobID != prior.EvacuationJobID ||
			node.ScheduleJobID != prior.ScheduleJobID || node.RebootJobID != prior.RebootJobID {
			*node = prior
		}
	}
	return result, err
}

func (s *Service) advanceRollingHost(ctx context.Context, job Job, lease string, plan RollingUpdatePlan,
	host RollingUpdateHost, result rollingUpdateResult, node *rollingHostResult,
) error {
	var queued func(pgx.Tx) error
	phase := node.Phase
	switch phase {
	case "preflight":
		if _, err := s.inspectRollingHost(ctx, job, plan, host, node, "", ""); err != nil {
			return err
		}
		placement, err := s.evacuation.Placement(ctx, job.OrganizationID, job.HostID, nil)
		if err != nil {
			return err
		}
		if placement.Paused {
			return agent.VMError{Code: "rolling_update_placement_changed"}
		}
		node.PauseID, node.PauseFrom, node.ResumeID = compute.NewID(), placement.Revision, compute.NewID()
		node.Phase = "maintenance"
	case "maintenance":
		placement, err := s.evacuation.Placement(ctx, job.OrganizationID, job.HostID, &cluster.HostPlacementChange{
			ID: node.PauseID, Revision: node.PauseFrom, Paused: true,
		})
		if err != nil {
			return err
		}
		if !placement.Paused || placement.Revision != node.PauseID {
			return agent.VMError{Code: "rolling_update_placement_changed"}
		}
		node.Phase = "evacuation"
	case "evacuation":
		if node.EvacuationJobID != "" {
			child, err := s.rollingChild(ctx, job, node.EvacuationJobID, EvacuateHost)
			if err != nil {
				return err
			}
			if clusterChildPending(child) {
				break
			}
			if err := confirmRollingChild(node, child); err != nil {
				return err
			}
			node.Phase = "schedule"
			break
		}
		current, err := s.inspectRollingHost(ctx, job, plan, host, node, node.PauseID, "")
		if err != nil {
			return err
		}
		if len(current.Workloads) == 0 {
			node.Phase = "schedule"
			break
		}
		node.EvacuationJobID = node.PauseID
		evacuation := HostEvacuationRequest{HostEvacuationSubmission: HostEvacuationSubmission{
			ID: node.EvacuationJobID, PreviewRevision: current.EvacuationRevision, PlacementRevision: node.PauseFrom,
		}, VMs: current.Workloads, RollingUpdateID: job.ID}
		queued = func(tx pgx.Tx) error { return s.queueRollingEvacuation(ctx, tx, job, evacuation) }
	case "schedule":
		if node.ScheduleJobID != "" {
			child, err := s.rollingChild(ctx, job, node.ScheduleJobID, BootUpdate)
			if err != nil {
				return err
			}
			if clusterChildPending(child) {
				break
			}
			if err := confirmRollingChild(node, child); err != nil {
				return err
			}
			node.Phase = "reboot"
			break
		}
		current, err := s.rollingBootGate(ctx, job, plan, host, node, "")
		if err != nil {
			return err
		}
		node.ScheduleJobID = compute.NewID()
		request := BootUpdateRequest{BootNodeCommand: update.BootNodeCommand{Action: "schedule", PlanID: host.PlanID,
			Revision: current.Revision, OperationID: node.ScheduleJobID, Channel: plan.Channel},
			SourceJobID: host.PreparationID, RollingUpdateID: job.ID}
		queued = func(tx pgx.Tx) error { return s.queueRollingBoot(ctx, tx, job, request) }
	case "reboot":
		current, err := s.rollingBootGate(ctx, job, plan, host, node, node.ScheduleJobID)
		if err != nil {
			return err
		}
		node.RebootJobID = compute.NewID()
		deadline := time.Now().UTC().Add(20 * time.Minute)
		node.HealthDeadline, node.Phase = &deadline, "health"
		request := BootUpdateRequest{BootNodeCommand: update.BootNodeCommand{Action: "reboot",
			PlanID: host.PlanID, Revision: current.Revision, OperationID: node.RebootJobID},
			SourceJobID: host.PreparationID, RollingUpdateID: job.ID}
		queued = func(tx pgx.Tx) error { return s.queueRollingBoot(ctx, tx, job, request) }
	case "health":
		ready, err := s.rollingHostHealthy(ctx, job, plan, host, node)
		if err != nil {
			return err
		}
		if !ready {
			break
		}
		placement, err := s.evacuation.Placement(ctx, job.OrganizationID, job.HostID, &cluster.HostPlacementChange{
			ID: node.ResumeID, Revision: node.PauseID, Paused: false,
		})
		if err != nil {
			return err
		}
		if placement.Paused || placement.Revision != node.ResumeID {
			return agent.VMError{Code: "rolling_update_placement_changed"}
		}
		node.Phase = "completed"
	default:
		return agent.VMError{Code: "rolling_update_unconfirmed"}
	}
	return s.saveRollingTurn(ctx, job, lease, result, node.Phase != phase, queued)
}

func (s *Service) inspectRollingHost(ctx context.Context, job Job, plan RollingUpdatePlan, host RollingUpdateHost,
	node *rollingHostResult, pauseID, reservationID string,
) (RollingHostInspection, error) {
	inspection, err := s.rollingUpdate.Inspect(ctx, job.OrganizationID, plan, host, pauseID, reservationID)
	if err != nil {
		return RollingHostInspection{}, err
	}
	node.Checks = inspection.Checks
	if slices.ContainsFunc(inspection.Checks, func(check RollingUpdateCheck) bool { return check.Code != "" }) {
		return RollingHostInspection{}, agent.VMError{Code: "rolling_update_preflight_blocked"}
	}
	return inspection, nil
}

func (s *Service) rollingBootGate(ctx context.Context, job Job, plan RollingUpdatePlan, host RollingUpdateHost,
	node *rollingHostResult, reservationID string,
) (update.BootNodeObservation, error) {
	current, err := s.inspectRollingHost(ctx, job, plan, host, node, node.PauseID, reservationID)
	if err != nil {
		return update.BootNodeObservation{}, err
	}
	pending, err := s.evacuationPendingWorkloads(ctx, job)
	if err != nil {
		return update.BootNodeObservation{}, err
	}
	if pending || len(current.Workloads) != 0 {
		return update.BootNodeObservation{}, agent.VMError{Code: "rolling_update_workloads_active"}
	}
	if !current.Boot.Valid() || (reservationID != "" && (current.Boot.Update == nil ||
		current.Boot.Update.State != "scheduled" || current.Boot.Update.OperationID != reservationID ||
		current.Boot.Update.PlanID != host.PlanID || current.Boot.Update.Channel != plan.Channel ||
		current.Boot.Update.Version != host.TargetVersion || current.Boot.Update.ReplaceConfig)) {
		return update.BootNodeObservation{}, agent.VMError{Code: "rolling_update_plan_changed"}
	}
	return current.Boot, nil
}

func (s *Service) rollingHostHealthy(ctx context.Context, job Job, plan RollingUpdatePlan, host RollingUpdateHost,
	node *rollingHostResult,
) (bool, error) {
	child, err := s.rollingChild(ctx, job, node.RebootJobID, BootUpdate)
	if err != nil {
		return false, err
	}
	if child.Status == "failed" || child.Status == "canceled" {
		return false, confirmRollingChild(node, child)
	}
	target, err := s.BootUpdateHealthTarget(ctx, job.OrganizationID, node.RebootJobID)
	if err != nil {
		return false, err
	}
	if target.HostID != host.ID || target.AgentID != host.NodeID || !target.Clustered || target.Prepared == nil ||
		target.Prepared.Version != host.TargetVersion || target.Prepared.ManifestID != plan.ManifestID ||
		target.Prepared.Channel != plan.Channel || target.Request.PlanID != host.PlanID {
		return false, agent.VMError{Code: "rolling_update_plan_changed"}
	}
	health := s.rollingUpdate.Health(ctx, job.OrganizationID, target)
	node.Checks = health.Checks
	switch health.State {
	case "ready":
		return true, nil
	case "waiting":
		if node.HealthDeadline != nil && time.Now().Before(*node.HealthDeadline) {
			return false, nil
		}
		return false, agent.VMError{Code: "rolling_update_health_timeout"}
	default:
		return false, agent.VMError{Code: "rolling_update_health_failed"}
	}
}

func (s *Service) rollingChild(ctx context.Context, parent Job, id, kind string) (Job, error) {
	var child Job
	err := s.db.QueryRow(ctx, "SELECT "+columns+` FROM jobs WHERE id=$1 AND organization_id=$2 AND actor_id=$3
		AND host_id=$4 AND kind=$5 AND request->>'rollingUpdateId'=$6`, id, parent.OrganizationID, parent.ActorID,
		parent.HostID, kind, parent.ID).Scan(child.destinations()...)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, agent.VMError{Code: "rolling_update_child_unconfirmed"}
	}
	return child, err
}

func clusterChildPending(job Job) bool {
	return job.Status == "queued" || job.Status == "running" || job.Status == "retrying"
}

func confirmRollingChild(node *rollingHostResult, job Job) error {
	if job.Status == "completed" {
		return nil
	}
	if job.ErrorCode != "" {
		node.Checks = []RollingUpdateCheck{{ID: "child", Code: job.ErrorCode}}
	}
	return agent.VMError{Code: "rolling_update_child_failed"}
}

func (s *Service) queueRollingEvacuation(ctx context.Context, tx pgx.Tx, parent Job, input HostEvacuationRequest) error {
	if !input.valid(parent.HostID) {
		return ErrInvalid
	}
	if _, err := lockEvacuationHost(ctx, tx, parent.OrganizationID, parent.HostID); err != nil {
		return err
	}
	pending, err := activeHostEvacuation(ctx, tx, parent.HostID, input.ID)
	if err != nil {
		return err
	}
	if pending {
		return ErrEvacuationActive
	}
	actor := auth.User{ID: parent.ActorID, OrganizationID: parent.OrganizationID}
	_, _, err = enqueue(ctx, tx, actor, parent.HostID, input.ID, EvacuateHost, input)
	return err
}

func (s *Service) queueRollingBoot(ctx context.Context, tx pgx.Tx, parent Job, request BootUpdateRequest) error {
	actor := auth.User{ID: parent.ActorID, OrganizationID: parent.OrganizationID}
	_, err := enqueueBootUpdate(ctx, tx, actor, parent.HostID, request.OperationID, request)
	return err
}

func (s *Service) saveRollingTurn(ctx context.Context, job Job, lease string, result rollingUpdateResult, changed bool,
	queueChild func(pgx.Tx) error,
) error {
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		updated, err := tx.Exec(ctx, `UPDATE jobs SET status='queued',result=$3,error_code='',attempts=greatest(attempts-1,0),
			available_at=clock_timestamp()+interval '3 seconds',lease_token=NULL,lease_until=NULL
			WHERE id=$1 AND lease_token=$2 AND status='running' AND lease_until>clock_timestamp() AND kind=$4`,
			job.ID, lease, result, RollingUpdate)
		if err != nil {
			return err
		}
		if updated.RowsAffected() != 1 {
			return errEvacuationLeaseLost
		}
		if err := verifyRollingActor(ctx, tx, job); err != nil {
			return err
		}
		if queueChild != nil {
			if err := queueChild(tx); err != nil {
				return err
			}
		}
		if changed {
			return event(ctx, tx, job.ID, "running", result.Hosts[len(result.Hosts)-1].Phase)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return errRollingUpdateQueued
}
