package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
)

const (
	ImportVM         = "vm.import"
	vmImportOnHost   = "vm_import_on_host"
	vmImportTransfer = "vm_import_transfer"
)

var ErrVMImportExportPermission = errors.New("managed export import requires export permission")
var ErrVMRecoveryPermission = errors.New("recovery disk import requires restore permission")

func (s *Service) VMImportExport(ctx context.Context, actor auth.User, host, id string) (compute.VMImportExport, error) {
	if !actor.Can(ExportVMPermission) {
		return compute.VMImportExport{}, ErrVMImportExportPermission
	}
	if !agent.ValidID(host) || !agent.ValidID(id) {
		return compute.VMImportExport{}, ErrInvalid
	}
	return readVMImportExport(ctx, s.db, actor.OrganizationID, host, id)
}

func readVMImportExport(ctx context.Context, query rowQueryer, organization, host, id string) (compute.VMImportExport, error) {
	var result []byte
	var sourceHost string
	var available bool
	err := query.QueryRow(ctx, `SELECT j.result, j.host_id::text, src.status='reachable' AND dst.status='reachable'
		AND src.capabilities @> '{"vmExportImport":true}'
		AND (j.host_id=dst.id OR dst.capabilities @> '{"vmImportTransfer":true}')
		FROM jobs j
		JOIN host_connections src ON src.id=j.host_id AND src.organization_id=j.organization_id
		JOIN host_connections dst ON dst.id=$3 AND dst.organization_id=j.organization_id
		WHERE j.id=$1 AND j.organization_id=$2 AND j.kind=$4 AND j.status='completed'`,
		id, organization, host, ExportVM).Scan(&result, &sourceHost, &available)
	if errors.Is(err, pgx.ErrNoRows) {
		return compute.VMImportExport{}, agent.VMError{Code: "vm_import_source"}
	}
	if err != nil {
		return compute.VMImportExport{}, err
	}
	if !available {
		return compute.VMImportExport{}, agent.VMError{Code: "vm_import_unavailable"}
	}
	source := compute.VMImportExport{ID: id}
	if sourceHost != host {
		source.HostID = sourceHost
	}
	if json.Unmarshal(result, &source.Artifact) != nil || !source.Valid() {
		return compute.VMImportExport{}, agent.VMError{Code: "vm_import_source"}
	}
	return source, nil
}

func (s *Service) SubmitVMImport(ctx context.Context, actor auth.User, host, id string, spec compute.VMImportSpec) (Job, error) {
	spec.Name = strings.TrimSpace(spec.Name)
	if !agent.ValidID(host) || !spec.Valid(id) {
		return Job{}, ErrInvalid
	}
	fromExport := spec.Source.Export != (compute.VMImportExport{})
	fromRecovery := spec.Source.Recovery != (compute.RecoverySystemDisk{})
	if fromRecovery && (!actor.Can(RestoreBackupPermission) || !actor.Can("vms.create")) {
		return Job{}, ErrVMRecoveryPermission
	}
	if fromExport && !actor.Can(ExportVMPermission) {
		return Job{}, ErrVMImportExportPermission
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
		for _, adapter := range spec.AdditionalNetworks.Items() {
			selection := agent.VMRequest{NetworkVLAN: adapter.VLAN, NetworkGeneration: adapter.Generation}
			if err := bindVMPortGroup(ctx, tx, host, id, ImportVM, &selection); err != nil {
				return err
			}
		}
		var created bool
		var err error
		job, created, err = enqueue(ctx, tx, actor, host, id, ImportVM, spec)
		if err != nil || !created {
			return err
		}
		if err := bindAddress(ctx, tx, actor, host, id, spec.Name, spec.NetworkVLAN, spec.NetworkGeneration, spec.CloudInit.Address, spec.CloudInit.Gateway, spec.CloudInit.DNS); err != nil {
			return err
		}
		var available, modernCPU bool
		if err := tx.QueryRow(ctx, `SELECT status='reachable' AND capabilities @> '{"vmDiskImport":true}'
			AND (NOT $3::boolean OR capabilities @> '{"vmPackageImport":true}')
			AND (NOT $4::boolean OR capabilities @> '{"vmXvaImport":true}')
			AND (NOT $5::boolean OR capabilities @> '{"vmMultipleNetworkAdapters":true}')
			AND (NOT $6::boolean OR capabilities @> '{"recoveryDiskImport":true}')
            AND (NOT $7::boolean OR capabilities @> '{"vmCloudInit":true}')
            AND (NOT $8::boolean OR capabilities @> '{"vmDocker":true}'),
			capabilities @> '{"vmImportModernCPU":true}'
			FROM host_connections WHERE id=$1 AND organization_id=$2`, host, actor.OrganizationID,
			spec.Source.Packaged(), compute.DiskImportSourceFormat(spec.Source.Name) == "xva",
			spec.Source.Suggested.AdditionalNetworkAdapters != "" || spec.Source.Suggested.PrimaryNICModel != "", fromRecovery, spec.CloudInit != (compute.CloudInit{}), spec.CloudInit.Docker).Scan(&available, &modernCPU); err != nil {
			return err
		}
		if !available {
			return agent.VMError{Code: "vm_import_unavailable"}
		}
		if spec.SystemDiskStorageID != "" {
			var offered bool
			if err := tx.QueryRow(ctx, `SELECT capabilities @> jsonb_build_object('vmMountedDiskImport', true,
				'vmDataStores',jsonb_build_array(jsonb_build_object('id',$2::text)))
				FROM host_connections WHERE id=$1`, host, spec.SystemDiskStorageID).Scan(&offered); err != nil {
				return err
			}
			if !offered {
				return agent.VMError{Code: "vm_import_datastore_unavailable"}
			}
		}
		if spec.ModernCPU && !modernCPU {
			return agent.VMError{Code: "vm_modern_cpu_unavailable"}
		}
		if fromExport {
			source, err := readVMImportExport(ctx, tx, actor.OrganizationID, host, spec.Source.Export.ID)
			if err != nil {
				return err
			}
			if source != spec.Source.Export {
				return agent.VMError{Code: "vm_import_changed"}
			}
		}
		return requireGuestFirmware(ctx, tx, host, spec.GuestFirmware)
	})
	return job, err
}

type hostJobPending struct{ phase string }

func (hostJobPending) Error() string { return "job is running on its host" }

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
	if !status.ValidFor(job.ID, spec) {
		return compute.VMImportStatus{}, agent.ErrProtocol
	}
	switch status.State {
	case "pending", "transferring":
		if job.StartedAt != nil && time.Since(*job.StartedAt) > 12*time.Hour+2*time.Minute {
			return compute.VMImportStatus{}, agent.VMError{Code: "vm_import_unknown"}
		}
		if status.State == "transferring" {
			return compute.VMImportStatus{}, hostJobPending{vmImportTransfer}
		}
		return compute.VMImportStatus{}, hostJobPending{vmImportOnHost}
	case "failed":
		return compute.VMImportStatus{}, agent.VMError{Code: status.ErrorCode}
	default:
		return status, nil
	}
}

func (s *Service) deferHostJob(ctx context.Context, job Job, lease, phase string) error {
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
