package jobs

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backup-engine"
)

func (s *Service) runDistributedRecoveryExercise(ctx context.Context, job Job, lease string, request preparedNetworkRecovery) (*backup.ReplicaNetworkExerciseStatus, error) {
	check, stopCheck := context.WithTimeout(ctx, 10*time.Second)
	err := s.checkDistributedExerciseBinding(check, job, request)
	stopCheck()
	if err != nil {
		return nil, err
	}
	lifetime, stopLifetime := context.WithTimeout(ctx, backup.ExerciseLifetime)
	defer stopLifetime()
	work, cancel := context.WithCancelCause(lifetime)
	defer cancel(context.Canceled)
	guard := func() error {
		check, stop := context.WithTimeout(work, 5*time.Second)
		defer stop()
		return s.holdDistributedExercise(check, job, lease)
	}
	if err := guard(); err != nil {
		return nil, err
	}
	guardDone := make(chan struct{})
	go func() {
		defer close(guardDone)
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-work.Done():
				return
			case <-ticker.C:
				if err := guard(); err != nil {
					cancel(err)
					return
				}
			}
		}
	}()
	status, err := coordinateRecoveryExercise(work, s.exerciseParticipant, job.OrganizationID, job.ID, request)
	cause := context.Cause(work)
	cancel(context.Canceled)
	<-guardDone
	if err != nil || cause != nil {
		var failure agent.VMError
		if errors.As(cause, &failure) {
			return nil, failure
		}
		// In the absence of final receipts the hosts may still be cleaning
		// up. A retry uses the original job ID and immutable point choices.
		return nil, agent.VMError{Code: replicaExerciseUnknown}
	}
	if status.State == "failed" {
		return &status, agent.VMError{Code: status.ErrorCode}
	}
	return &status, nil
}

func (s *Service) checkDistributedExerciseBinding(ctx context.Context, job Job, request preparedNetworkRecovery) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var plan RecoveryPlanInput
		err := tx.QueryRow(ctx, `SELECT configuration FROM recovery_plan_runs
			WHERE id=$1 AND organization_id=$2 AND actor_id=$3 AND status='running'`,
			request.PlanRunID, job.OrganizationID, job.ActorID).Scan(&plan)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (!plan.valid() || !request.matchesPlan(plan))) {
			return agent.ErrProtocol
		}
		if err != nil {
			return err
		}
		if err := checkRecoveryPlanSites(ctx, tx, job.OrganizationID, plan); err != nil {
			if errors.Is(err, ErrRecoveryPlanMapping) {
				return agent.VMError{Code: "backup_check_unavailable"}
			}
			return err
		}
		rows, err := tx.Query(ctx, `SELECT position,job_id::text,host_id::text,request
			FROM recovery_plan_run_steps WHERE run_id=$1 ORDER BY position`, request.PlanRunID)
		if err != nil {
			return err
		}
		defer rows.Close()
		found := 0
		for rows.Next() {
			var position int
			var stepJob, host string
			var saved preparedReplicaExercise
			if err := rows.Scan(&position, &stepJob, &host, &saved); err != nil {
				return err
			}
			if position != found || position >= len(request.VMs) || (position == 0 && stepJob != job.ID) ||
				host != request.DestinationHosts[position] || !saved.CapturedAt.Equal(request.CapturedAt[position]) ||
				!reflect.DeepEqual(saved.ReplicaRestoreCheckRequest, request.VMs[position].ReplicaRestoreCheckRequest) {
				return agent.ErrProtocol
			}
			found++
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if found != len(request.VMs) {
			return agent.ErrProtocol
		}
		var reserved []string
		if err := tx.QueryRow(ctx, `SELECT COALESCE(array_agg(host_id::text ORDER BY host_id::text),'{}')
			FROM recovery_exercise_hosts WHERE job_id=$1`, job.ID).Scan(&reserved); err != nil {
			return err
		}
		targets := slices.Clone(request.DestinationHosts)
		slices.Sort(targets)
		slices.Sort(reserved)
		if !slices.Equal(reserved, slices.Compact(targets)) {
			return agent.ErrProtocol
		}
		return nil
	})
}

func (s *Service) holdDistributedExercise(ctx context.Context, job Job, lease string) error {
	allowed, err := organizationPermission(ctx, s.db, job.OrganizationID, job.ActorID, CheckReplicaRestorePermission)
	if err != nil {
		return err
	}
	if !allowed {
		return agent.VMError{Code: replicaExerciseRevoked}
	}
	change, err := s.db.Exec(ctx, `UPDATE jobs SET lease_until=now()+interval '60 seconds'
		WHERE id=$1 AND lease_token=$2 AND status='running' AND lease_until>now()`, job.ID, lease)
	if err != nil {
		return err
	}
	if change.RowsAffected() != 1 {
		return agent.VMError{Code: replicaExerciseUnknown}
	}
	return nil
}

func coordinateRecoveryExercise(ctx context.Context, dial exerciseParticipantDial, org, session string,
	request preparedNetworkRecovery,
) (backup.ReplicaNetworkExerciseStatus, error) {
	if !request.valid() || !request.distributed() {
		return backup.ReplicaNetworkExerciseStatus{}, backup.ErrExerciseProtocol
	}
	started := time.Now()
	now := func() time.Time { return started.Add(time.Since(started)).UTC() }
	relay := newExerciseRelay(ctx, request)
	defer relay.close()
	if err := relay.open(dial, org, session); err != nil {
		return backup.ReplicaNetworkExerciseStatus{}, err
	}
	status := backup.ReplicaNetworkExerciseStatus{
		StartedAt: started.UTC(), Steps: make([]backup.ReplicaNetworkExerciseStep, len(request.VMs)),
		Observations: make([]backup.ReplicaExerciseObservation, len(request.VMs)),
	}
	positions := make(map[string]int, len(request.VMs))
	probe := func(position int) (bool, error) {
		observation := &status.Observations[position]
		if observation.ReadyAt.IsZero() || !observation.StoppedAt.IsZero() {
			return false, nil
		}
		message, err := relay.exchange(relay.positions[position],
			backup.ReplicaExerciseMessage{Kind: backup.ExerciseProbe, Slot: relay.slots[position]},
			backup.ExerciseRunning, backup.ExerciseStopped)
		if err != nil {
			return false, err
		}
		if message.Kind == backup.ExerciseStopped {
			observation.StoppedAt = now()
			return false, nil
		}
		return true, nil
	}
	for i, vm := range request.VMs {
		kind := backup.ExerciseStart
		for _, dependency := range vm.DependsOn {
			running, err := probe(positions[dependency])
			if err != nil {
				return backup.ReplicaNetworkExerciseStatus{}, err
			}
			if !running {
				kind = backup.ExerciseSkip
				break
			}
		}
		host, slot := relay.positions[i], relay.slots[i]
		status.Observations[i].DecisionAt = now()
		message, err := relay.exchange(host, backup.ReplicaExerciseMessage{Kind: kind, Slot: slot}, backup.ExerciseStep)
		if err != nil {
			return backup.ReplicaNetworkExerciseStatus{}, err
		}
		step := &status.Steps[i]
		if message.Decode(step) != nil || !step.ValidParticipantStep(vm, false) ||
			(step.State == "skipped") != (kind == backup.ExerciseSkip) ||
			(step.Result != nil && step.Result.Report != nil && !step.Result.CapturedAt.Equal(request.CapturedAt[i])) {
			return backup.ReplicaNetworkExerciseStatus{}, backup.ErrExerciseProtocol
		}
		if step.State == "completed" {
			status.Observations[i].ReadyAt = now()
		}
		positions[vm.VMID] = i
	}
	// Check the whole dependency graph before any host stops its guests.
	for i := range request.VMs {
		if _, err := probe(i); err != nil {
			return backup.ReplicaNetworkExerciseStatus{}, err
		}
	}
	for _, host := range relay.hosts {
		if err := relay.send(host, backup.ReplicaExerciseMessage{Kind: backup.ExerciseFinish}); err != nil {
			return backup.ReplicaNetworkExerciseStatus{}, err
		}
	}
	for _, host := range relay.hosts {
		message, err := relay.reply(host, 0, backup.ExerciseFinished)
		if err != nil {
			return backup.ReplicaNetworkExerciseStatus{}, err
		}
		var final backup.ReplicaExerciseParticipantResult
		if message.Decode(&final) != nil || !final.Valid(host.input) {
			return backup.ReplicaNetworkExerciseStatus{}, backup.ErrExerciseProtocol
		}
		for slot, position := range host.positions {
			step := final.Steps[slot]
			provisional := status.Steps[position]
			if !sameExerciseReceipt(provisional, step) {
				return backup.ReplicaNetworkExerciseStatus{}, backup.ErrExerciseProtocol
			}
			observation := &status.Observations[position]
			if provisional.State == "completed" && step.ErrorCode == "backup_check_failed" && observation.StoppedAt.IsZero() {
				observation.StoppedAt = now()
			}
			if step.State == "completed" && !observation.StoppedAt.IsZero() {
				step.State, step.ErrorCode = "failed", "backup_check_failed"
				step.Result.State, step.Result.ErrorCode, step.Result.Report.ErrorCode = step.State, step.ErrorCode, step.ErrorCode
			}
			status.Steps[position] = step
		}
	}
	status.FinishedAt = now()
	setDistributedExerciseOutcome(&status)
	if !request.validateDistributedResult(status) {
		return backup.ReplicaNetworkExerciseStatus{}, backup.ErrExerciseProtocol
	}
	return status, nil
}
