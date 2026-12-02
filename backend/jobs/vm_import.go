package jobs

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
)

const (
	ImportVM       = "vm.import"
	vmImportOnHost = "vm_import_on_host"
)

func (s *Service) SubmitVMImport(ctx context.Context, actor auth.User, host, id string, spec compute.VMImportSpec) (Job, error) {
	spec.Name = strings.TrimSpace(spec.Name)
	if !agent.ValidID(host) || !spec.Valid(id) {
		return Job{}, ErrInvalid
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, actor.OrganizationID, host); err != nil {
			return err
		}
		network := agent.VMRequest{NetworkVLAN: spec.NetworkVLAN, NetworkGeneration: spec.NetworkGeneration}
		if err := bindVMPortGroup(ctx, tx, host, id, ImportVM, &network); err != nil {
			return err
		}
		spec.NetworkGeneration = network.NetworkGeneration
		var created bool
		var err error
		job, created, err = enqueue(ctx, tx, actor, host, id, ImportVM, spec)
		if err != nil || !created {
			return err
		}
		var available bool
		if err := tx.QueryRow(ctx, `SELECT status='reachable' AND capabilities @> '{"vmDiskImport":true}'
			AND (NOT $3::boolean OR capabilities @> '{"vmPackageImport":true}')
			FROM host_connections WHERE id=$1 AND organization_id=$2`, host, actor.OrganizationID, spec.Source.Packaged()).Scan(&available); err != nil {
			return err
		}
		if !available {
			return agent.VMError{Code: "vm_import_unavailable"}
		}
		return requireGuestFirmware(ctx, tx, host, spec.GuestFirmware)
	})
	return job, err
}

type vmTransferPending struct{ phase string }

func (vmTransferPending) Error() string { return "VM transfer is running on its host" }

func (s *Service) runVMImport(ctx context.Context, job Job) (compute.VMImportStatus, error) {
	var spec compute.VMImportSpec
	if err := json.Unmarshal(job.Request, &spec); err != nil {
		return compute.VMImportStatus{}, err
	}
	if s.importVM == nil {
		return compute.VMImportStatus{}, agent.VMError{Code: "vm_import_unavailable"}
	}
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	status, err := s.importVM(work, job.OrganizationID, job.HostID, job.ID, spec)
	if err != nil {
		return compute.VMImportStatus{}, err
	}
	if !status.Valid(job.ID, spec.Source) {
		return compute.VMImportStatus{}, agent.ErrProtocol
	}
	switch status.State {
	case "pending":
		if job.StartedAt != nil && time.Since(*job.StartedAt) > 12*time.Hour+2*time.Minute {
			return compute.VMImportStatus{}, agent.VMError{Code: "vm_import_unknown"}
		}
		return compute.VMImportStatus{}, vmTransferPending{vmImportOnHost}
	case "failed":
		return compute.VMImportStatus{}, agent.VMError{Code: status.ErrorCode}
	default:
		return status, nil
	}
}

func (s *Service) deferVMTransfer(ctx context.Context, job Job, lease, phase string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		row, err := tx.Exec(ctx, `UPDATE jobs SET status='queued',phase=$3,error_code='',attempts=0,
			available_at=now()+interval '3 seconds',lease_token=NULL,lease_until=NULL
			WHERE id=$1 AND lease_token=$2 AND status='running'`, job.ID, lease, phase)
		if err != nil || row.RowsAffected() == 0 || job.Phase == phase {
			return err
		}
		return event(ctx, tx, job.ID, phase, "")
	})
}

func (s *Service) ResumeVMImport(ctx context.Context, actor auth.User, id string) error {
	return s.resumeDiskChange(ctx, actor, id, ImportVM)
}
