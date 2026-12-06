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
)

const (
	LiveMigrateVM                  = "vm.host.live_migrate"
	liveMigrationOnHost            = "vm_live_migration_on_host"
	liveMigrationResultUnconfirmed = "vm_live_migration_unconfirmed"
	liveMigrationAwaitingSource    = "vm_live_migration_waiting_for_source"
	liveMigrationCopyingDisk       = "vm_live_migration_copying_disk"
	liveMigrationAwaitingDisk      = "vm_live_migration_waiting_for_disk"
	liveMigrationContinuing        = "vm_live_migration_continuing"
	liveMigrationSourceBootMissing = "vm_live_migration_source_boot_unconfirmed"
	liveMigrationTargetBootMissing = "vm_live_migration_destination_boot_unconfirmed"
)

var (
	ErrLiveMigrationUnavailable  = errors.New("the live migration job worker is not configured")
	ErrLiveMigrationCannotResume = errors.New("the live migration job does not await recovery")
	errLiveMigrationLeaseLost    = errors.New("the live migration job lease is no longer held")
)

// LiveMigrationFlowProvider resolves the scoped agents and quorum authority
// used by a migration job. The returned cleanup releases those connections.
type LiveMigrationFlowProvider func(ctx context.Context, organization, source, destination string,
	request LiveMigrationRequest,
) (flow LiveMigrationFlow, cleanup func(), err error)

type queuedLiveMigration struct {
	LiveMigrationRequest
	VMID              string `json:"vmId"`
	DestinationHostID string `json:"destinationHostId"`
}

type LiveMigrationSubmission struct {
	ID                string `json:"id"`
	VMID              string `json:"-"`
	SourceHostID      string `json:"sourceHostId"`
	DestinationHostID string `json:"destinationHostId"`
	ReviewRevision    string `json:"reviewRevision"`
}

func (input LiveMigrationSubmission) Valid() bool {
	return agent.ValidID(input.ID) && agent.ValidID(input.VMID) && agent.ValidID(input.SourceHostID) &&
		agent.ValidID(input.DestinationHostID) && input.SourceHostID != input.DestinationHostID && compute.ValidMediaDigest(input.ReviewRevision)
}

// ReplayLiveMigration resolves a lost submission response even after the
// reservation or ownership has changed since the original check.
func (s *Service) ReplayLiveMigration(ctx context.Context, actor auth.User, input LiveMigrationSubmission) (Job, error) {
	if !input.Valid() {
		return Job{}, ErrInvalid
	}
	var job Job
	err := s.db.QueryRow(ctx, `SELECT `+columns+` FROM jobs WHERE organization_id=$1 AND id=$2`, actor.OrganizationID, input.ID).
		Scan(job.destinations()...)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	if err != nil {
		return Job{}, err
	}
	var saved queuedLiveMigration
	if job.Kind != LiveMigrateVM || job.ActorID != actor.ID || job.HostID != input.SourceHostID ||
		json.Unmarshal(job.Request, &saved) != nil || saved.VMID != input.VMID || saved.DestinationHostID != input.DestinationHostID ||
		!saved.Valid() || saved.Preparation.Handoff.ID != input.ID || saved.Preparation.Handoff.Previous.VM.ID != input.VMID ||
		saved.ReviewRevision() != input.ReviewRevision {
		return Job{}, ErrConflict
	}
	return job, nil
}

func (s *Service) SubmitLiveMigration(ctx context.Context, actor auth.User, sourceHost, destinationHost string,
	request LiveMigrationRequest,
) (Job, error) {
	if s.liveMigration == nil {
		return Job{}, ErrLiveMigrationUnavailable
	}
	if !request.Valid() || !agent.ValidID(sourceHost) || !agent.ValidID(destinationHost) || sourceHost == destinationHost {
		return Job{}, ErrInvalid
	}
	move := request.Preparation.Handoff
	input := queuedLiveMigration{LiveMigrationRequest: request, VMID: move.Previous.VM.ID, DestinationHostID: destinationHost}
	return s.submitPreparedVMChange(ctx, actor, sourceHost, move.ID, input.VMID, LiveMigrateVM, "vmPower", input,
		func(tx pgx.Tx, target string, prior json.RawMessage) error {
			if prior != nil {
				return nil // enqueue verifies that the complete original request matches.
			}
			if !request.Network.Valid() {
				return agent.VMError{Code: "live_migration_network_not_configured"}
			}
			if !request.CPU.Valid() {
				return agent.VMError{Code: "live_migration_cpu_unavailable"}
			}
			return checkLiveMigrationInventory(ctx, tx, actor.OrganizationID, target, input)
		})
}

func checkLiveMigrationInventory(ctx context.Context, tx pgx.Tx, organization, source string, input queuedLiveMigration) error {
	move := input.Preparation.Handoff
	var sourceID, destinationID string
	var vm agent.Resource
	err := tx.QueryRow(ctx, `SELECT source.agent_id::text,destination.agent_id::text,r.observed_state
		FROM host_connections source JOIN host_resources r ON r.host_id=source.id
		JOIN host_connections destination ON destination.organization_id=source.organization_id AND destination.id=$3
		WHERE source.id=$1 AND source.organization_id=$2 AND source.status='reachable' AND destination.status='reachable'
		AND COALESCE(destination.capabilities->>'vmCreate','false')='true'
		AND r.external_id=$4 AND r.kind='vm' AND r.present AND r.observation_valid`,
		source, organization, input.DestinationHostID, input.VMID).Scan(&sourceID, &destinationID, &vm)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if sourceID != move.Previous.Owner.NodeID || destinationID != move.Destination.NodeID {
		return cluster.ErrOwnershipConflict
	}
	if vm.ExternalID != input.VMID || vm.Status != "running" || vm.Paused || vm.ConfigurationRevision != input.Preparation.DefinitionRevision {
		return agent.VMError{Code: "vm_revision_changed"}
	}
	return nil
}

func (s *Service) ResumeLiveMigration(ctx context.Context, actor auth.User, id string) error {
	if s.liveMigration == nil {
		return ErrLiveMigrationUnavailable
	}
	return s.resumeRecoverableHostJob(ctx, actor, id, LiveMigrateVM, "", ErrLiveMigrationCannotResume)
}

type liveMigrationPending struct{ code string }

func (pending liveMigrationPending) Error() string { return pending.code }

func (s *Service) runLiveMigration(ctx context.Context, job Job, lease string) (compute.LiveMigrationActivation, error) {
	var empty compute.LiveMigrationActivation
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	initialCheck := s.checkLiveMigrationCancellation(work, job, lease)
	if initialCheck != nil && !errors.Is(initialCheck, errLiveMigrationCancelRequested) {
		return empty, agent.VMError{Code: liveMigrationResultUnconfirmed}
	}
	unconfirmed := liveMigrationResultUnconfirmed
	if initialCheck != nil {
		unconfirmed = liveMigrationCancelUnconfirmed
	}
	var input queuedLiveMigration
	if err := json.Unmarshal(job.Request, &input); err != nil || !input.Valid() || input.Preparation.Handoff.ID != job.ID ||
		input.VMID != input.Preparation.Handoff.Previous.VM.ID || !agent.ValidID(input.DestinationHostID) || input.DestinationHostID == job.HostID {
		if initialCheck == nil {
			unconfirmed = "invalid_live_migration"
		}
		return empty, agent.VMError{Code: unconfirmed}
	}
	if s.liveMigration == nil {
		return empty, agent.VMError{Code: unconfirmed}
	}
	checkpoint, err := s.loadLiveMigrationCheckpoint(work, job, lease)
	if err != nil || !checkpoint.ValidFor(input.LiveMigrationRequest) {
		return empty, agent.VMError{Code: unconfirmed}
	}
	if checkpoint.Phase == LiveMigrationCompleted {
		return checkpoint.Activation, nil
	}
	flow, cleanup, err := s.liveMigration(work, job.OrganizationID, job.HostID, input.DestinationHostID, input.LiveMigrationRequest)
	if err != nil {
		return empty, agent.VMError{Code: unconfirmed}
	}
	if cleanup != nil {
		defer cleanup()
	}
	previous := checkpoint.Phase
	flow.beforePhase = func(ctx context.Context, _ string) error {
		return s.checkLiveMigrationCancellation(ctx, job, lease)
	}
	save := func(ctx context.Context, next LiveMigrationCheckpoint) error {
		if err := s.saveLiveMigrationCheckpoint(ctx, job, lease, previous, next); err != nil {
			return err
		}
		previous = next.Phase
		return nil
	}
	result, err := flow.Run(work, input.LiveMigrationRequest, checkpoint, save)
	if errors.Is(err, errLiveMigrationCancelRequested) {
		cancelErr := flow.cancel(work, input.LiveMigrationRequest)
		switch {
		case cancelErr == nil:
			return empty, errLiveMigrationCanceled
		case errors.Is(cancelErr, cluster.ErrLiveMigrationCutover):
			if err := s.rejectLiveMigrationCancellation(work, job, lease); err != nil {
				return empty, agent.VMError{Code: liveMigrationCancelUnconfirmed}
			}
			result, err = flow.Run(work, input.LiveMigrationRequest, result, save)
		default:
			return empty, agent.VMError{Code: liveMigrationCancelUnconfirmed}
		}
	}
	if err != nil {
		var hardware agent.VMError
		if errors.As(err, &hardware) && liveMigrationCompatibilityFailure(hardware.Code) {
			return empty, hardware
		}
		if result.Phase == "" {
			switch {
			case errors.Is(err, cluster.ErrHostPlacementPaused):
				return empty, agent.VMError{Code: "host_placement_paused"}
			case errors.Is(err, cluster.ErrLiveMigrationSourceBootUnconfirmed):
				return empty, agent.VMError{Code: liveMigrationSourceBootMissing}
			case errors.Is(err, cluster.ErrLiveMigrationTargetBootUnconfirmed):
				return empty, agent.VMError{Code: liveMigrationTargetBootMissing}
			}
		}
		if result.Phase == liveMigrationTransferQueued && liveMigrationWaitsForSource(err) {
			return empty, liveMigrationPending{code: liveMigrationAwaitingSource}
		}
		if result.Phase == liveMigrationDiskOffered && errors.Is(err, errLiveMigrationDiskCopying) {
			return empty, liveMigrationPending{code: liveMigrationCopyingDisk}
		}
		if result.Phase == liveMigrationContinued && input.usesSeparateDisk() && liveMigrationWaitsForSource(err) {
			return empty, liveMigrationPending{code: liveMigrationAwaitingDisk}
		}
		if errors.Is(err, context.DeadlineExceeded) && work.Err() != nil && previous != checkpoint.Phase {
			// The worker reached its execution window after making durable
			// progress. A new lease resumes the same operation.
			return empty, liveMigrationPending{code: liveMigrationContinuing}
		}
		return empty, agent.VMError{Code: liveMigrationResultUnconfirmed}
	}
	return result.Activation, nil
}

func liveMigrationCompatibilityFailure(code string) bool {
	switch code {
	case "vm_zfs_pool_unavailable", "vm_storage_policy_mismatch", "vm_disk_capacity",
		"live_migration_cpu_unsupported", "live_migration_cpu_mismatch", "live_migration_cpu_unavailable",
		"live_migration_network_address", "live_migration_network_vlan", "live_migration_network_mtu", "live_migration_network_unreachable":
		return true
	default:
		return false
	}
}

func liveMigrationWaitsForSource(err error) bool {
	var host agent.VMError
	if errors.As(err, &host) {
		return host.Code == "live_migration_not_ready"
	}
	return errors.Is(err, cluster.ErrLiveMigrationNotReady) && !errors.Is(err, cluster.ErrConsensusUnavailable) &&
		!errors.Is(err, cluster.ErrOwnershipConflict) && !errors.Is(err, compute.ErrLiveMigrationTransferFailed)
}

func (s *Service) loadLiveMigrationCheckpoint(ctx context.Context, job Job, lease string) (LiveMigrationCheckpoint, error) {
	var checkpoint LiveMigrationCheckpoint
	err := s.db.QueryRow(ctx, `UPDATE jobs SET lease_until=clock_timestamp()+interval '60 seconds'
		WHERE id=$1 AND organization_id=$2 AND kind=$3 AND status='running' AND lease_token=$4 AND lease_until>clock_timestamp()
		RETURNING COALESCE(live_migration_checkpoint,'{}'::jsonb)`, job.ID, job.OrganizationID, LiveMigrateVM, lease).Scan(&checkpoint)
	if errors.Is(err, pgx.ErrNoRows) {
		return checkpoint, errLiveMigrationLeaseLost
	}
	return checkpoint, err
}

func (s *Service) saveLiveMigrationCheckpoint(ctx context.Context, job Job, lease, previous string, next LiveMigrationCheckpoint) error {
	stages := liveMigrationStages(next.DiskReservation != nil)
	position := slices.Index(stages, previous)
	if position < 0 || position+1 >= len(stages) || stages[position+1] != next.Phase {
		return ErrConflict
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		change, err := tx.Exec(ctx, `UPDATE jobs SET live_migration_checkpoint=$5,phase=$6,lease_until=clock_timestamp()+interval '60 seconds'
			WHERE id=$1 AND organization_id=$2 AND kind=$3 AND status='running' AND lease_token=$4 AND lease_until>clock_timestamp()
			AND COALESCE(live_migration_checkpoint->>'phase','')=$7`, job.ID, job.OrganizationID, LiveMigrateVM, lease, next, liveMigrationOnHost, previous)
		if err != nil {
			return err
		}
		if change.RowsAffected() == 0 {
			return errLiveMigrationLeaseLost
		}
		return event(ctx, tx, job.ID, "live_migration_phase", next.Phase)
	})
}

func (s *Service) deferLiveMigration(ctx context.Context, job Job, lease string, pending liveMigrationPending) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		change, err := tx.Exec(ctx, `UPDATE jobs SET status='retrying',error_code=$4,attempts=greatest(attempts-1,0),
			available_at=clock_timestamp()+interval '2 seconds',lease_token=NULL,lease_until=NULL
			WHERE id=$1 AND lease_token=$2 AND status='running' AND lease_until>clock_timestamp() AND kind=$3`,
			job.ID, lease, LiveMigrateVM, pending.code)
		if err != nil || change.RowsAffected() == 0 || job.ErrorCode == pending.code {
			return err
		}
		return event(ctx, tx, job.ID, "retrying", pending.code)
	})
}
