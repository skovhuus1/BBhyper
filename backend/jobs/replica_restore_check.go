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
	"virtualization-platform/backup-engine"
)

const CheckReplicaRestore = "vm.replica.check"
const CheckReplicaRestorePermission = "vms.recovery.exercise"
const replicaExerciseRevoked = "vm_replica_check_permission_revoked"
const replicaExerciseUnknown = "vm_replica_check_unknown"

var ErrReplicaExercisePermission = errors.New("replica recovery exercise privileges are required")

type ReplicaExerciseSummary struct {
	ID        string                            `json:"id"`
	Status    string                            `json:"status"`
	ErrorCode string                            `json:"errorCode,omitempty"`
	Result    *backup.ReplicaRestoreCheckStatus `json:"result,omitempty"`
}

type ReplicaExercisePoint struct {
	ID                  string                   `json:"id"`
	VMID                string                   `json:"vmId"`
	VMName              string                   `json:"vmName"`
	SourceHostID        string                   `json:"sourceHostId"`
	SourceHostName      string                   `json:"sourceHostName"`
	SourceStoreID       string                   `json:"sourceStoreId,omitempty"`
	SourceDatacenterID  string                   `json:"sourceDatacenterId"`
	DestinationHostID   string                   `json:"destinationHostId"`
	DestinationHostName string                   `json:"destinationHostName"`
	TargetDatacenterID  string                   `json:"targetDatacenterId"`
	StoreName           string                   `json:"storeName"`
	Available           bool                     `json:"available"`
	Receipt             agent.ReplicaPeerReceipt `json:"receipt"`
	LastExercise        *ReplicaExerciseSummary  `json:"lastExercise,omitempty"`
}

type preparedReplicaExercise struct {
	backup.ReplicaRestoreCheckRequest
	CapturedAt time.Time `json:"capturedAt"`
}

const replicaExercisePageSize = 25

const replicaExercisePointFrom = ` FROM jobs point
	JOIN host_connections target ON target.organization_id=point.organization_id AND target.id::text=point.request->>'destinationHostId'
	LEFT JOIN LATERAL (
		SELECT item FROM jsonb_array_elements(COALESCE(target.capabilities->'vmDataStores','[]'::jsonb)) item
		WHERE item->>'id'=point.request->>'destinationStoreId' LIMIT 1
	) store ON true`

const replicaExerciseAvailable = `COALESCE(target.status='reachable' AND target.last_contact>=now()-interval '2 minutes'
	AND target.capabilities @> '{"vmReplicaRestoreCheck":true}' AND store.item IS NOT NULL,false)`

const replicaExercisePointWhere = ` WHERE point.organization_id=$1 AND point.kind='vm.storage.replicate-peer'
	AND point.status='completed' AND point.result->'receipt' IS NOT NULL`

func (s *Service) ReplicaExercisePoints(ctx context.Context, organization string, offset int) ([]ReplicaExercisePoint, bool, error) {
	if offset < 0 || offset > 10000 {
		return nil, false, ErrInvalid
	}
	rows, err := s.db.Query(ctx, `SELECT point.id::text,point.request->>'vmId',point.request->>'destinationStoreId',point.result,
		COALESCE(vm.observed_state->>'name',point.request->>'vmId'),COALESCE(point.host_id::text,''),
		COALESCE(source.name,point.host_id::text,''),COALESCE(source.datacenter_id::text,''),
		target.id::text,target.name,target.datacenter_id::text,COALESCE(store.item->>'name',point.request->>'destinationStoreId'),`+
		replicaExerciseAvailable+`,recent.id::text,COALESCE(recent.status,''),COALESCE(recent.error_code,''),recent.result`+replicaExercisePointFrom+`
		LEFT JOIN host_connections source ON source.id=point.host_id AND source.organization_id=point.organization_id
		LEFT JOIN host_resources vm ON vm.host_id=point.host_id AND vm.kind='vm' AND vm.external_id=point.request->>'vmId'
		LEFT JOIN LATERAL (
			SELECT id,status,error_code,result FROM jobs
			WHERE organization_id=point.organization_id AND kind='vm.replica.check' AND request->>'pointId'=point.id::text
			ORDER BY created_at DESC,id DESC LIMIT 1
		) recent ON true`+replicaExercisePointWhere+
		` ORDER BY point.created_at DESC,point.id DESC LIMIT $2 OFFSET $3`, organization, replicaExercisePageSize+1, offset)
	if err != nil {
		return nil, false, err
	}
	points, err := pgx.AppendRows(make([]ReplicaExercisePoint, 0), rows, func(row pgx.CollectableRow) (ReplicaExercisePoint, error) {
		var point ReplicaExercisePoint
		var result PeerReplicationResult
		var store string
		var latestID *string
		var latest ReplicaExerciseSummary
		err := row.Scan(&point.ID, &point.VMID, &store, &result, &point.VMName, &point.SourceHostID,
			&point.SourceHostName, &point.SourceDatacenterID, &point.DestinationHostID, &point.DestinationHostName,
			&point.TargetDatacenterID, &point.StoreName, &point.Available,
			&latestID, &latest.Status, &latest.ErrorCode, &latest.Result)
		if err != nil {
			return point, err
		}
		confirmed, err := confirmedPeerPoint(point.ID, point.VMID, store, result, time.Now().UTC())
		if err != nil {
			return point, err
		}
		point.Receipt = confirmed.Receipt
		point.SourceStoreID = result.SourcePoint.DestinationStoreID
		if latestID != nil {
			latest.ID = *latestID
			point.LastExercise = &latest
		}
		return point, nil
	})
	if err != nil {
		return nil, false, err
	}
	if len(points) > replicaExercisePageSize {
		return points[:replicaExercisePageSize], true, nil
	}
	return points, false, nil
}

func (s *Service) SubmitReplicaExercise(ctx context.Context, actor auth.User, id, point string, settings backup.RestoreCheckSettings) (Job, error) {
	if !agent.ValidID(id) || !agent.ValidID(point) || !settings.Valid() {
		return Job{}, ErrInvalid
	}
	if len(settings.Arguments) == 0 {
		settings.Arguments = nil
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		allowed, err := organizationPermission(ctx, tx, actor.OrganizationID, actor.ID, CheckReplicaRestorePermission)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrReplicaExercisePermission
		}
		err = tx.QueryRow(ctx, `SELECT `+columns+` FROM jobs WHERE id=$1 AND organization_id=$2`,
			id, actor.OrganizationID).Scan(job.destinations()...)
		if err == nil {
			var saved preparedReplicaExercise
			if job.Kind != CheckReplicaRestore || job.ActorID != actor.ID || json.Unmarshal(job.Request, &saved) != nil ||
				saved.PointID != point || saved.TimeoutSeconds != settings.TimeoutSeconds || saved.Application != settings.Application ||
				!slices.Equal(saved.Arguments, settings.Arguments) {
				return ErrConflict
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var result PeerReplicationResult
		var vm, store, destination string
		var available bool
		err = tx.QueryRow(ctx, `SELECT point.request->>'vmId',point.request->>'destinationStoreId',
			target.id::text,point.result,`+replicaExerciseAvailable+replicaExercisePointFrom+replicaExercisePointWhere+`
			AND point.id=$2`, actor.OrganizationID, point).Scan(&vm, &store, &destination, &result, &available)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !available {
			return ErrPowerUnavailable
		}
		request, err := replicaExerciseRequest(point, vm, store, result, settings)
		if err != nil {
			return err
		}
		if err := reserveRecoveryExerciseHosts(ctx, tx, []string{destination}, id); err != nil {
			return err
		}
		job, _, err = enqueue(ctx, tx, actor, destination, id, CheckReplicaRestore, request)
		return err
	})
	if replicaExerciseBusy(err) {
		return Job{}, ErrBackupCheckBusy
	}
	return job, err
}

func replicaExerciseRequest(point, vm, store string, result PeerReplicationResult, settings backup.RestoreCheckSettings) (preparedReplicaExercise, error) {
	confirmed, err := confirmedPeerPoint(point, vm, store, result, time.Now().UTC())
	if err != nil {
		return preparedReplicaExercise{}, err
	}
	receipt := confirmed.Receipt
	request := preparedReplicaExercise{ReplicaRestoreCheckRequest: backup.ReplicaRestoreCheckRequest{
		VMID: vm, ReplicaID: receipt.ReplicaID, StoreID: store, PointID: point,
		ManifestSHA256: receipt.ManifestSHA256, RestoreCheckSettings: settings,
	}, CapturedAt: receipt.CapturedAt}
	if !request.Valid() {
		return preparedReplicaExercise{}, agent.ErrProtocol
	}
	return request, nil
}

func replicaExerciseBusy(err error) bool {
	var databaseError *pgconn.PgError
	return errors.As(err, &databaseError) && databaseError.ConstraintName == "jobs_replica_check_active_host"
}

func (s *Service) ResumeReplicaExercise(ctx context.Context, actor auth.User, id string) error {
	if !actor.Can(CheckReplicaRestorePermission) {
		return ErrReplicaExercisePermission
	}
	err := s.resumeDiskChange(ctx, actor, id, CheckReplicaRestore)
	if errors.Is(err, ErrNotFound) {
		return s.resumeDiskChange(ctx, actor, id, CheckReplicaNetwork)
	}
	return err
}

func (s *Service) runReplicaExercise(ctx context.Context, job Job) (*backup.ReplicaRestoreCheckStatus, error) {
	var request preparedReplicaExercise
	if json.Unmarshal(job.Request, &request) != nil || !request.Valid() || request.CapturedAt.IsZero() {
		return nil, agent.VMError{Code: "invalid_backup_check"}
	}
	if s.checkReplicaRestore == nil {
		return nil, agent.VMError{Code: "backup_check_unavailable"}
	}
	allowed, err := organizationPermission(ctx, s.db, job.OrganizationID, job.ActorID, CheckReplicaRestorePermission)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, agent.VMError{Code: replicaExerciseRevoked}
	}
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	status, err := s.checkReplicaRestore(work, job.OrganizationID, job.HostID, job.ID, request.ReplicaRestoreCheckRequest)
	if err != nil {
		return nil, err
	}
	if !status.Valid(job.ID, request.ReplicaRestoreCheckRequest) ||
		(status.Report != nil && !status.CapturedAt.Equal(request.CapturedAt)) {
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
