package jobs

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backup-engine"
)

var ErrRecoveryPlanMapping = errors.New("the recovery plan refers to a host outside its site")
var ErrRecoveryPlanPoint = errors.New("a confirmed replica is missing for a recovery plan member")
var ErrRecoveryPlanRunning = errors.New("the recovery plan has an active exercise")
var ErrRecoveryPlanTestNetwork = errors.New("exercise network mappings must be valid and use a single destination host")

const maxRecoveryObjectiveSeconds = int64(time.Duration(1<<63-1) / time.Second)

type RecoveryPlanVM struct {
	VMID               string                         `json:"vmId"`
	SourceHostID       string                         `json:"sourceHostId"`
	SourceStoreID      string                         `json:"sourceStoreId,omitempty"`
	DestinationHostID  string                         `json:"destinationHostId"`
	DestinationStoreID string                         `json:"destinationStoreId"`
	DependsOn          []string                       `json:"dependsOn,omitempty"`
	ExerciseNetwork    *backup.ReplicaExerciseNetwork `json:"exerciseNetwork,omitempty"`
	backup.RestoreCheckSettings
}

type RecoveryPlanInput struct {
	Name                  string                   `json:"name"`
	PrimaryDatacenterID   string                   `json:"primaryDatacenterId"`
	SecondaryDatacenterID string                   `json:"secondaryDatacenterId"`
	RPOSeconds            int                      `json:"rpoSeconds"`
	RTOSeconds            int                      `json:"rtoSeconds"`
	Replication           *RecoveryPlanReplication `json:"replication,omitempty"`
	VMs                   []RecoveryPlanVM         `json:"vms"`
}

type RecoveryPlan struct {
	ID        string            `json:"id"`
	Revision  string            `json:"revision"`
	Config    RecoveryPlanInput `json:"config"`
	UpdatedAt time.Time         `json:"updatedAt"`
}

func (input RecoveryPlanInput) valid() bool {
	if strings.TrimSpace(input.Name) == "" || input.Name != strings.TrimSpace(input.Name) ||
		len(input.Name) > 160 || strings.IndexFunc(input.Name, unicode.IsControl) >= 0 ||
		!agent.ValidID(input.PrimaryDatacenterID) || !agent.ValidID(input.SecondaryDatacenterID) ||
		input.PrimaryDatacenterID == input.SecondaryDatacenterID || len(input.VMs) < 1 ||
		input.RPOSeconds < 1 || int64(input.RPOSeconds) > maxRecoveryObjectiveSeconds ||
		input.RTOSeconds < 1 || int64(input.RTOSeconds) > maxRecoveryObjectiveSeconds {
		return false
	}
	if input.Replication != nil && (input.Replication.IntervalMinutes < 1 || input.Replication.IntervalMinutes > 525600) {
		return false
	}
	earlier := make(map[string]bool, len(input.VMs))
	for _, vm := range input.VMs {
		if !agent.ValidID(vm.VMID) || earlier[vm.VMID] || !agent.ValidID(vm.SourceHostID) ||
			!agent.ValidID(vm.DestinationHostID) || vm.DestinationHostID == vm.SourceHostID ||
			!agent.ValidID(vm.DestinationStoreID) || !vm.RestoreCheckSettings.Valid() || len(vm.DependsOn) > len(earlier) ||
			((vm.SourceStoreID != "" || input.replicationEnabled()) && !agent.ValidID(vm.SourceStoreID)) {
			return false
		}
		dependencies := make(map[string]bool, len(vm.DependsOn))
		for _, dependency := range vm.DependsOn {
			if !earlier[dependency] || dependencies[dependency] {
				return false
			}
			dependencies[dependency] = true
		}
		earlier[vm.VMID] = true
	}
	return input.validateExerciseNetworks() == nil
}

func (input RecoveryPlanInput) networked() bool {
	return len(input.VMs) > 0 && input.VMs[0].ExerciseNetwork != nil
}

func (input RecoveryPlanInput) validateExerciseNetworks() error {
	var mappings []backup.ReplicaExerciseNetwork
	for _, vm := range input.VMs {
		if vm.ExerciseNetwork != nil {
			mappings = append(mappings, *vm.ExerciseNetwork)
		}
	}
	if len(mappings) != 0 && (len(mappings) != len(input.VMs) || !backup.ValidReplicaExerciseNetworks(mappings)) {
		return ErrRecoveryPlanTestNetwork
	}
	return nil
}

const recoveryPlanColumns = `id::text,revision::text,configuration,updated_at`

func scanRecoveryPlan(row pgx.Row) (RecoveryPlan, error) {
	var plan RecoveryPlan
	err := row.Scan(&plan.ID, &plan.Revision, &plan.Config, &plan.UpdatedAt)
	return plan, err
}

func (s *Service) RecoveryPlans(ctx context.Context, organization string) ([]RecoveryPlan, error) {
	rows, err := s.db.Query(ctx, `SELECT `+recoveryPlanColumns+` FROM recovery_plans WHERE organization_id=$1
		ORDER BY updated_at DESC,id`, organization)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows(make([]RecoveryPlan, 0), rows, func(row pgx.CollectableRow) (RecoveryPlan, error) {
		return scanRecoveryPlan(row)
	})
}

func (s *Service) SaveRecoveryPlan(ctx context.Context, actor auth.User, id, revision string, input RecoveryPlanInput) (RecoveryPlan, error) {
	input.Name = strings.TrimSpace(input.Name)
	if err := input.validateExerciseNetworks(); err != nil {
		return RecoveryPlan{}, err
	}
	if !agent.ValidID(id) || (revision != "" && !agent.ValidID(revision)) || !input.valid() {
		return RecoveryPlan{}, ErrInvalid
	}
	var plan RecoveryPlan
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireReplicaExercisePermission(ctx, tx, actor); err != nil {
			return err
		}
		if err := checkRecoveryPlanSites(ctx, tx, actor.OrganizationID, input); err != nil {
			return err
		}
		var row pgx.Row
		if revision == "" {
			row = tx.QueryRow(ctx, `INSERT INTO recovery_plans(id,organization_id,primary_datacenter_id,secondary_datacenter_id,configuration)
				VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING RETURNING `+recoveryPlanColumns,
				id, actor.OrganizationID, input.PrimaryDatacenterID, input.SecondaryDatacenterID, input)
		} else {
			row = tx.QueryRow(ctx, `UPDATE recovery_plans SET primary_datacenter_id=$3,secondary_datacenter_id=$4,
				configuration=$5,revision=gen_random_uuid(),updated_at=now() WHERE id=$1 AND organization_id=$2 AND revision=$6
				RETURNING `+recoveryPlanColumns, id, actor.OrganizationID, input.PrimaryDatacenterID, input.SecondaryDatacenterID, input, revision)
		}
		var err error
		plan, err = scanRecoveryPlan(row)
		if errors.Is(err, pgx.ErrNoRows) && revision == "" {
			plan, err = scanRecoveryPlan(tx.QueryRow(ctx, `SELECT `+recoveryPlanColumns+` FROM recovery_plans
				WHERE id=$1 AND organization_id=$2 AND configuration=$3::jsonb`, id, actor.OrganizationID, input))
			if err == nil {
				return nil
			}
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if err := syncRecoveryReplication(ctx, tx, actor, id, input); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs(organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,'vm.recovery-plan.save','saved')`, actor.OrganizationID, actor.ID, id)
		return err
	})
	return plan, err
}

func checkRecoveryPlanSites(ctx context.Context, tx pgx.Tx, org string, input RecoveryPlanInput) error {
	for _, vm := range input.VMs {
		var count int
		err := tx.QueryRow(ctx, `SELECT count(*) FROM host_connections WHERE organization_id=$1 AND
			((id=$2 AND datacenter_id=$3) OR (id=$4 AND datacenter_id=$5))`, org,
			vm.SourceHostID, input.PrimaryDatacenterID, vm.DestinationHostID, input.SecondaryDatacenterID).Scan(&count)
		if err != nil {
			return err
		}
		if count != 2 {
			return ErrRecoveryPlanMapping
		}
	}
	return nil
}

func requireReplicaExercisePermission(ctx context.Context, tx pgx.Tx, actor auth.User) error {
	allowed, err := organizationPermission(ctx, tx, actor.OrganizationID, actor.ID, CheckReplicaRestorePermission)
	if err == nil && !allowed {
		return ErrReplicaExercisePermission
	}
	return err
}
