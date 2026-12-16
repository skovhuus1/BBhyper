package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
)

const PowerVM = "vm.power"

const (
	shutdownDispatching = "vm_shutdown_dispatching"
	shutdownAccepted    = "vm_shutdown_accepted"
	shutdownRequested   = "vm_shutdown_requested"
)

var (
	ErrVMAmbiguous      = errors.New("the VM is present on more than one host")
	ErrPowerBusy        = errors.New("the VM already has an active operation")
	ErrPowerUnavailable = errors.New("the host cannot perform VM power operations")
)

type PowerRequest struct {
	ResourceID string              `json:"resourceId,omitempty"`
	VMID       string              `json:"vmId"`
	Action     compute.PowerAction `json:"action"`
}

func (s *Service) SubmitPower(ctx context.Context, actor auth.User, hostID, id string, input PowerRequest, confirmed bool) (Job, error) {
	if input.ResourceID != "" || !agent.ValidID(id) || !agent.ValidID(input.VMID) || (hostID != "" && !agent.ValidID(hostID)) ||
		input.Action.Target() == "" || (input.Action.RequiresConfirmation() && !confirmed) {
		return Job{}, ErrInvalid
	}
	return s.submitVMChange(ctx, actor, hostID, id, input.VMID, PowerVM, "vmPower", input)
}

func (s *Service) submitVMChange(ctx context.Context, actor auth.User, hostID, id, vmID, kind, capability string, input any) (Job, error) {
	return s.submitPreparedVMChange(ctx, actor, hostID, id, vmID, kind, capability, input, nil)
}

func (s *Service) submitPreparedVMChange(ctx context.Context, actor auth.User, hostID, id, vmID, kind, capability string, input any,
	prepare func(pgx.Tx, string, json.RawMessage) error,
) (Job, error) {
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if prepare != nil {
			if err := lockVMStorageRequest(ctx, tx, id); err != nil {
				return err
			}
		}
		var savedHost, savedActor string
		var savedInput json.RawMessage
		err := tx.QueryRow(ctx, `SELECT host_id::text,actor_id::text,request FROM jobs WHERE id=$1 AND organization_id=$2 AND kind=$3`,
			id, actor.OrganizationID, kind).Scan(&savedHost, &savedActor, &savedInput)
		if err == nil {
			if savedActor != actor.ID || (hostID != "" && hostID != savedHost) {
				return ErrConflict
			}
			if prepare != nil {
				if err := prepare(tx, savedHost, savedInput); err != nil {
					return err
				}
			}
			job, _, err = enqueue(ctx, tx, actor, savedHost, id, kind, input)
			return err
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		target, err := locateVM(ctx, tx, actor.OrganizationID, hostID, vmID, capability)
		if err != nil {
			return err
		}
		if prepare != nil {
			if err := prepare(tx, target, nil); err != nil {
				return err
			}
		}
		job, err = enqueueVMChange(ctx, tx, actor, target, id, vmID, kind, input)
		return err
	})
	return job, err
}

func enqueueVMChange(ctx context.Context, tx pgx.Tx, actor auth.User, host, id, vm, kind string, input any) (Job, error) {
	var installing bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM jobs WHERE host_id=$1 AND (
		(kind='vm.filesystem.restore' AND id=$2::uuid AND status IN ('queued','running','retrying','recovery_required')) OR
		(status IN ('queued','running','retrying') AND (
			(kind IN ('vm.create','vm.create-with-media','backup.restore') AND id=$2::uuid) OR
			(kind='vm.finish-installation' AND request->>'vmId'=$2::text)))))`, host, vm).Scan(&installing)
	if err != nil {
		return Job{}, err
	}
	if installing {
		return Job{}, ErrPowerBusy
	}
	job, _, err := enqueue(ctx, tx, actor, host, id, kind, input)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.ConstraintName == "jobs_active_vm_change" || pgErr.ConstraintName == "jobs_active_peer_replica_target") {
		return Job{}, ErrPowerBusy
	}
	return job, err
}

func locateVM(ctx context.Context, tx pgx.Tx, org, host, vm, capability string) (string, error) {
	var target *string
	if host != "" {
		target = &host
	}
	rows, err := tx.Query(ctx, `SELECT h.id::text,h.status='reachable' AND coalesce((h.capabilities->>$4::text)::boolean,false)
		FROM host_resources r JOIN host_connections h ON h.id=r.host_id
		WHERE r.present AND r.kind='vm' AND r.external_id=$3 AND h.organization_id=$1 AND ($2::uuid IS NULL OR h.id=$2)
		LIMIT 2 FOR UPDATE OF r`, org, target, vm, capability)
	if err != nil {
		return "", err
	}
	type match struct {
		host      string
		available bool
	}
	matching, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (match, error) {
		var m match
		err := row.Scan(&m.host, &m.available)
		return m, err
	})
	if err != nil {
		return "", err
	}
	switch {
	case len(matching) == 0:
		return "", ErrNotFound
	case len(matching) > 1:
		return "", ErrVMAmbiguous
	case !matching[0].available:
		return "", ErrPowerUnavailable
	default:
		return matching[0].host, nil
	}
}

func (s *Service) runPower(ctx context.Context, job Job, lease string, input PowerRequest) (agent.VMResult, error) {
	if input.ResourceID != "" {
		var permitted bool
		err := s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM scoped_vm_power WHERE org=$1 AND user_id=$2 AND resource_id=$3 AND host_id=$4 AND vm_id=$5)`, job.OrganizationID, job.ActorID, input.ResourceID, job.HostID, input.VMID).Scan(&permitted)
		if err != nil {
			return agent.VMResult{}, err
		}
		if !permitted {
			return agent.VMResult{}, agent.VMError{Code: "permission_denied"}
		}
	}
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	var report func(agent.ShutdownProgress)
	if input.Action == compute.PowerShutdown {
		if err := s.recordShutdownStage(work, job.ID, lease, shutdownDispatching); err != nil {
			return agent.VMResult{}, err
		}
		report = func(progress agent.ShutdownProgress) {
			stage := shutdownAccepted
			if progress.Requested {
				stage = shutdownRequested
			}
			_ = s.recordShutdownStage(work, job.ID, lease, stage)
		}
	}
	return s.powerVM(work, job.OrganizationID, job.HostID, input.VMID,
		agent.PowerInput{OperationID: job.ID, Action: input.Action}, report)
}

func (s *Service) recordShutdownStage(ctx context.Context, id, lease, stage string) error {
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	row, err := s.db.Exec(probe, `UPDATE jobs SET phase=CASE
		WHEN phase=$5 OR (phase=$4 AND $3=$6) THEN phase ELSE $3 END
		WHERE id=$1 AND lease_token=$2 AND kind='vm.power' AND status='running'`,
		id, lease, stage, shutdownAccepted, shutdownRequested, shutdownDispatching)
	if err == nil && row.RowsAffected() == 0 {
		return ErrConflict
	}
	return err
}

// SubmitScopedPower resolves the immutable inventory row before delegating
// to the same queue and VM lock as an organization-wide power command.
func (s *Service) SubmitScopedPower(ctx context.Context, actor auth.User, resource, id string, action compute.PowerAction, confirmed bool) (Job, error) {
	if !agent.ValidID(id) || !agent.ValidID(resource) || action.Target() == "" || action.RequiresConfirmation() && !confirmed {
		return Job{}, ErrInvalid
	}
	var host, vm string
	err := s.db.QueryRow(ctx, `SELECT host_id::text,vm_id FROM scoped_vm_power WHERE org=$1 AND user_id=$2 AND resource_id=$3`, actor.OrganizationID, actor.ID, resource).Scan(&host, &vm)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	if err != nil {
		return Job{}, err
	}
	if !agent.ValidID(vm) {
		return Job{}, ErrPowerUnavailable
	}
	return s.submitPreparedVMChange(ctx, actor, host, id, vm, PowerVM, "vmPower", PowerRequest{ResourceID: resource, VMID: vm, Action: action}, func(tx pgx.Tx, target string, _ json.RawMessage) error {
		var allowed bool
		err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM scoped_vm_power WHERE org=$1 AND user_id=$2 AND resource_id=$3 AND host_id=$4 AND vm_id=$5)`, actor.OrganizationID, actor.ID, resource, target, vm).Scan(&allowed)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrNotFound
		}
		return nil
	})
}
