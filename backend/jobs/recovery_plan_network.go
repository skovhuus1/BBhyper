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
)

const CheckReplicaNetwork = "vm.replica.network-check"

type preparedNetworkRecovery struct {
	backup.ReplicaNetworkExerciseRequest
	PlanRunID        string      `json:"planRunId"`
	CapturedAt       []time.Time `json:"capturedAt"`
	DestinationHosts []string    `json:"destinationHosts,omitempty"`
}

func (request preparedNetworkRecovery) valid() bool {
	if !agent.ValidID(request.PlanRunID) || !request.Valid() || len(request.CapturedAt) != len(request.VMs) {
		return false
	}
	for _, captured := range request.CapturedAt {
		if captured.IsZero() {
			return false
		}
	}
	if len(request.DestinationHosts) != 0 {
		if len(request.DestinationHosts) != len(request.VMs) {
			return false
		}
		hosts := make(map[string]bool)
		for _, host := range request.DestinationHosts {
			if !agent.ValidID(host) {
				return false
			}
			hosts[host] = true
		}
		return len(hosts) > 1
	}
	return true
}

func (request preparedNetworkRecovery) distributed() bool { return len(request.DestinationHosts) != 0 }

func (request preparedNetworkRecovery) validateResult(status backup.ReplicaNetworkExerciseStatus) bool {
	if request.distributed() {
		return request.validateDistributedResult(status)
	}
	if !status.Valid(request.ReplicaNetworkExerciseRequest) {
		return false
	}
	for i, step := range status.Steps {
		if step.Result != nil && step.Result.Report != nil && !step.Result.CapturedAt.Equal(request.CapturedAt[i]) {
			return false
		}
	}
	return true
}

func enqueueNetworkRecovery(ctx context.Context, tx pgx.Tx, actor auth.User, host, jobID string, request preparedNetworkRecovery) error {
	if !request.valid() || (request.distributed() && request.DestinationHosts[0] != host) {
		return agent.ErrProtocol
	}
	hostStores := make(map[string][]string)
	for i, vm := range request.VMs {
		target := host
		if request.distributed() {
			target = request.DestinationHosts[i]
		}
		hostStores[target] = append(hostStores[target], vm.StoreID)
	}
	targets := make([]string, 0, len(hostStores))
	for target := range hostStores {
		targets = append(targets, target)
	}
	if err := reserveRecoveryExerciseHosts(ctx, tx, targets, jobID); err != nil {
		return err
	}
	for _, target := range targets {
		if err := checkNetworkExerciseHost(ctx, tx, actor.OrganizationID, target, request.distributed(), hostStores[target]); err != nil {
			return err
		}
	}
	_, _, err := enqueue(ctx, tx, actor, host, jobID, CheckReplicaNetwork, request)
	if replicaExerciseBusy(err) {
		return ErrBackupCheckBusy
	}
	if err != nil || !request.distributed() {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO recovery_exercise_hosts(job_id, host_id)
		SELECT $1, id::uuid FROM unnest($2::text[]) AS destinations(id)`, jobID, targets)
	return err
}

// All exercise entry points take these locks before creating a job. The
// existing host index covers old jobs, and the reservation table covers the
// additional hosts that a distributed job owns until it is resolved.
func reserveRecoveryExerciseHosts(ctx context.Context, tx pgx.Tx, hosts []string, jobID string) error {
	ordered := slices.Clone(hosts)
	slices.Sort(ordered)
	for _, host := range slices.Compact(ordered) {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('bbhyper.recovery.exercise:' || $1::text,0))`, host); err != nil {
			return err
		}
	}
	var busy bool
	err := tx.QueryRow(ctx, `WITH destinations AS (SELECT id::uuid FROM unnest($1::text[]) AS target(id))
		SELECT EXISTS (
			SELECT 1 FROM jobs j JOIN destinations d ON d.id=j.host_id
			WHERE j.id<>$2 AND j.kind IN ('vm.replica.check','vm.replica.network-check')
				AND j.status IN ('queued','running','retrying','recovery_required')
			UNION ALL
			SELECT 1 FROM recovery_exercise_hosts h JOIN destinations d ON d.id=h.host_id
				JOIN jobs j ON j.id=h.job_id
			WHERE j.id<>$2 AND j.status IN ('queued','running','retrying','recovery_required')
		)`, hosts, jobID).Scan(&busy)
	if err != nil {
		return err
	}
	if busy {
		return ErrBackupCheckBusy
	}
	return nil
}

func checkNetworkExerciseHost(ctx context.Context, tx pgx.Tx, org, host string, distributed bool, stores []string) error {
	var available bool
	err := tx.QueryRow(ctx, `SELECT status='reachable' AND last_contact>=now()-interval '2 minutes'
		AND capabilities @> '{"vmReplicaNetworkExercise":true}'
		AND (NOT $4 OR capabilities @> '{"vmReplicaExerciseParticipant":true}')
		AND NOT EXISTS (SELECT 1 FROM unnest($3::text[]) AS needed(store_id)
			WHERE NOT COALESCE(capabilities->'vmDataStores','[]'::jsonb)
				@> jsonb_build_array(jsonb_build_object('id',needed.store_id)))
		FROM host_connections WHERE id=$1 AND organization_id=$2 FOR SHARE`, host, org, stores, distributed).Scan(&available)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !available) {
		return ErrPowerUnavailable
	}
	return err
}

func (s *Service) runReplicaNetworkExercise(ctx context.Context, job Job, lease string) (*backup.ReplicaNetworkExerciseStatus, error) {
	var request preparedNetworkRecovery
	if json.Unmarshal(job.Request, &request) != nil || !request.valid() {
		return nil, agent.VMError{Code: "invalid_backup_check"}
	}
	if request.distributed() && request.DestinationHosts[0] != job.HostID {
		return nil, agent.VMError{Code: "invalid_backup_check"}
	}
	if (!request.distributed() && s.checkReplicaNetwork == nil) || (request.distributed() && s.exerciseParticipant == nil) {
		return nil, agent.VMError{Code: "backup_check_unavailable"}
	}
	allowed, err := organizationPermission(ctx, s.db, job.OrganizationID, job.ActorID, CheckReplicaRestorePermission)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, agent.VMError{Code: replicaExerciseRevoked}
	}
	if request.distributed() {
		return s.runDistributedRecoveryExercise(ctx, job, lease, request)
	}
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	status, err := s.checkReplicaNetwork(work, job.OrganizationID, job.HostID, job.ID, request.ReplicaNetworkExerciseRequest)
	if err != nil {
		return nil, err
	}
	if !request.validateResult(status) {
		return nil, agent.ErrProtocol
	}
	switch status.State {
	case "pending":
		if job.StartedAt != nil && time.Since(*job.StartedAt) > 12*time.Hour+2*time.Minute {
			return nil, agent.VMError{Code: replicaExerciseUnknown}
		}
		return nil, hostJobPending{backupCheckOnHost}
	case "failed":
		return &status, agent.VMError{Code: status.ErrorCode}
	default:
		return &status, nil
	}
}

type networkRecoveryJob struct {
	id        string
	state     string
	errorCode string
	result    *backup.ReplicaNetworkExerciseStatus
}

func describeNetworkRecovery(ctx context.Context, tx pgx.Tx, org string, detail *RecoveryPlanRunDetail) error {
	job, err := readNetworkRecoveryJob(ctx, tx, detail.ID, org, detail.Config)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(detail.Steps) != len(detail.Config.VMs) {
		return agent.ErrProtocol
	}
	detail.NetworkJobID = job.id
	for i := range detail.Steps {
		step := &detail.Steps[i]
		if step.Status == "queued" {
			step.Status, step.ErrorCode = job.state, job.errorCode
		}
		if job.result != nil && len(job.result.Steps) != 0 {
			report := job.result.Steps[i]
			step.Status, step.ErrorCode = report.State, report.ErrorCode
			step.Result, step.AddressVerified = report.Result, &report.AddressVerified
		}
	}
	return nil
}

func readNetworkRecoveryJob(ctx context.Context, tx pgx.Tx, run, org string, input RecoveryPlanInput) (networkRecoveryJob, error) {
	var job networkRecoveryJob
	var request preparedNetworkRecovery
	err := tx.QueryRow(ctx, `SELECT j.id::text,j.status,COALESCE(j.error_code,''),j.request,j.result
		FROM recovery_plan_run_steps step JOIN jobs j ON j.id=step.job_id AND j.host_id=step.host_id
		WHERE step.run_id=$1 AND step.position=0 AND j.organization_id=$2 AND j.kind=$3`,
		run, org, CheckReplicaNetwork).Scan(&job.id, &job.state, &job.errorCode, &request, &job.result)
	if err != nil {
		return job, err
	}
	if request.PlanRunID != run || !request.valid() || len(request.VMs) != len(input.VMs) ||
		(job.result != nil && (job.result.State != job.state || !request.validateResult(*job.result))) {
		return networkRecoveryJob{}, agent.ErrProtocol
	}
	if !request.matchesPlan(input) {
		return networkRecoveryJob{}, agent.ErrProtocol
	}
	return job, nil
}

func (request preparedNetworkRecovery) matchesPlan(input RecoveryPlanInput) bool {
	if len(request.VMs) != len(input.VMs) || len(request.VMs) == 0 {
		return false
	}
	for i, vm := range input.VMs {
		queued := request.VMs[i]
		dest := input.VMs[0].DestinationHostID
		if request.distributed() {
			dest = request.DestinationHosts[i]
		}
		if dest != vm.DestinationHostID || vm.ExerciseNetwork == nil || queued.VMID != vm.VMID ||
			queued.StoreID != vm.DestinationStoreID || queued.TimeoutSeconds != vm.TimeoutSeconds ||
			queued.Application != vm.Application || !slices.Equal(queued.Arguments, vm.Arguments) ||
			queued.ReplicaExerciseNetwork != *vm.ExerciseNetwork || !slices.Equal(queued.DependsOn, vm.DependsOn) {
			return false
		}
	}
	return true
}

func reconcileNetworkRecovery(ctx context.Context, tx pgx.Tx, run, org string, input RecoveryPlanInput) (bool, error) {
	job, err := readNetworkRecoveryJob(ctx, tx, run, org, input)
	if errors.Is(err, pgx.ErrNoRows) {
		job = networkRecoveryJob{state: "failed", errorCode: recoveryStepJobMissing}
	} else if err != nil {
		return false, err
	}
	if job.state != "completed" && job.state != "failed" {
		return false, deferRecoveryRun(ctx, tx, run)
	}
	if job.state == "completed" && job.result == nil {
		return false, agent.ErrProtocol
	}
	for i := range input.VMs {
		state, code := "failed", job.errorCode
		if job.result != nil && len(job.result.Steps) != 0 {
			state, code = job.result.Steps[i].State, job.result.Steps[i].ErrorCode
		}
		if err := recordRecoveryStep(ctx, tx, run, i, state, code); err != nil {
			return false, err
		}
	}
	var rpo, rto *int64
	var rpoMet, rtoMet *bool
	if job.result != nil {
		rpo, rto = job.result.ActualRPOSeconds, job.result.ActualRTOSeconds
		if rpo != nil {
			oldest := job.result.Steps[0].Result.CapturedAt
			for _, step := range job.result.Steps[1:] {
				if step.Result.CapturedAt.Before(oldest) {
					oldest = step.Result.CapturedAt
				}
			}
			met := !job.result.StartedAt.After(oldest.Add(time.Duration(input.RPOSeconds) * time.Second))
			rpoMet = &met
		}
		if rto != nil {
			var lastReady time.Time
			for i, step := range job.result.Steps {
				ready := step.Result.Report.ReadyAt
				if len(job.result.Observations) != 0 {
					ready = job.result.Observations[i].ReadyAt
				}
				if ready.After(lastReady) {
					lastReady = ready
				}
			}
			met := !lastReady.After(job.result.StartedAt.Add(time.Duration(input.RTOSeconds) * time.Second))
			rtoMet = &met
		}
	}
	_, err = tx.Exec(ctx, `UPDATE recovery_plan_runs SET status=$2,finished_at=now(),
		actual_rpo_seconds=$3,rpo_target_met=$4,actual_rto_seconds=$5,rto_target_met=$6 WHERE id=$1`,
		run, job.state, rpo, rpoMet, rto, rtoMet)
	return true, err
}
