package jobs

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
)

const PowerVM = "vm.power"

var (
	ErrVMAmbiguous      = errors.New("the VM is present on more than one host")
	ErrPowerBusy        = errors.New("the VM already has an active operation")
	ErrPowerUnavailable = errors.New("the host cannot perform VM power operations")
)

type PowerRequest struct {
	VMID   string              `json:"vmId"`
	Action compute.PowerAction `json:"action"`
}

func (s *Service) SubmitPower(ctx context.Context, actor auth.User, hostID, id string, input PowerRequest, confirmed bool) (Job, error) {
	if !agent.ValidID(id) || !agent.ValidID(input.VMID) || (hostID != "" && !agent.ValidID(hostID)) ||
		input.Action.Target() == "" || (input.Action.RequiresConfirmation() && !confirmed) {
		return Job{}, ErrInvalid
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var savedHost string
		err := tx.QueryRow(ctx, `SELECT host_id::text FROM jobs WHERE id=$1 AND organization_id=$2 AND kind=$3`,
			id, actor.OrganizationID, PowerVM).Scan(&savedHost)
		if err == nil {
			if hostID != "" && hostID != savedHost {
				return ErrConflict
			}
			job, _, err = enqueue(ctx, tx, actor, savedHost, id, PowerVM, input)
			return err
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		target, err := locatePowerVM(ctx, tx, actor.OrganizationID, hostID, input.VMID)
		if err != nil {
			return err
		}
		var installing bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM jobs WHERE host_id=$1
			AND status IN ('queued','running','retrying') AND (
				(kind IN ('vm.create','vm.create-with-media') AND id=$2::uuid) OR
				(kind='vm.finish-installation' AND request->>'vmId'=$2::text)))`,
			target, input.VMID).Scan(&installing)
		if err != nil {
			return err
		}
		if installing {
			return ErrPowerBusy
		}
		job, _, err = enqueue(ctx, tx, actor, target, id, PowerVM, input)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.ConstraintName == "jobs_active_vm_power" {
			return ErrPowerBusy
		}
		return err
	})
	return job, err
}

func locatePowerVM(ctx context.Context, tx pgx.Tx, org, host, vm string) (string, error) {
	var target *string
	if host != "" {
		target = &host
	}
	rows, err := tx.Query(ctx, `SELECT h.id::text,h.status='reachable' AND coalesce((h.capabilities->>'vmPower')::boolean,false)
		FROM host_resources r JOIN host_connections h ON h.id=r.host_id
		WHERE r.present AND r.kind='vm' AND r.external_id=$3 AND h.organization_id=$1 AND ($2::uuid IS NULL OR h.id=$2)
		LIMIT 2`, org, target, vm)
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

func (s *Service) runPower(ctx context.Context, job Job, input PowerRequest) (agent.VMResult, error) {
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	return s.powerVM(work, job.OrganizationID, job.HostID, input.VMID,
		agent.PowerInput{OperationID: job.ID, Action: input.Action})
}
