package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
	"virtualization-platform/storage-engine"
)

type VMStoragePolicy struct {
	ID                 string                        `json:"id"`
	Revision           int64                         `json:"revision"`
	Name               string                        `json:"name"`
	Requirements       storage.VMStorageRequirements `json:"requirements"`
	AutomaticBalancing bool                          `json:"automaticBalancing,omitempty"`
}

func (s *Service) ListVMStoragePolicies(ctx context.Context, organization string) ([]VMStoragePolicy, error) {
	rows, err := s.db.Query(ctx, `SELECT id,revision,name,requirements,balancing_actor IS NOT NULL FROM vm_storage_policies
		WHERE organization_id=$1 AND archived_at IS NULL ORDER BY lower(name),id`, organization)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows(make([]VMStoragePolicy, 0), rows, func(row pgx.CollectableRow) (VMStoragePolicy, error) {
		var policy VMStoragePolicy
		err := row.Scan(&policy.ID, &policy.Revision, &policy.Name, &policy.Requirements, &policy.AutomaticBalancing)
		return policy, err
	})
}

func (s *Service) SaveVMStoragePolicy(ctx context.Context, actor auth.User, policy VMStoragePolicy) (VMStoragePolicy, error) {
	policy.Name = strings.TrimSpace(policy.Name)
	if !agent.ValidID(policy.ID) || policy.Revision < 0 || !compute.ValidStoragePolicyName(policy.Name) ||
		!policy.Requirements.Valid() || (policy.AutomaticBalancing && policy.Requirements.MinimumFreeGiB == 0) {
		return VMStoragePolicy{}, ErrInvalid
	}
	var balancingActor *string
	if policy.AutomaticBalancing {
		balancingActor = &actor.ID
	}
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		action := "storage.policy.update"
		var row pgx.Row
		if policy.Revision == 0 {
			action = "storage.policy.create"
			row = tx.QueryRow(ctx, `INSERT INTO vm_storage_policies (id,organization_id,revision,name,requirements,balancing_actor)
				VALUES ($1,$2,1,$3,$4,$5) RETURNING revision`, policy.ID, actor.OrganizationID, policy.Name, policy.Requirements, balancingActor)
		} else {
			row = tx.QueryRow(ctx, `UPDATE vm_storage_policies SET revision=revision+1,name=$3,requirements=$4,balancing_actor=$6
				WHERE id=$1 AND organization_id=$2 AND revision=$5 AND archived_at IS NULL RETURNING revision`,
				policy.ID, actor.OrganizationID, policy.Name, policy.Requirements, policy.Revision, balancingActor)
		}
		if err := row.Scan(&policy.Revision); err != nil {
			return storagePolicyWriteError(err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO vm_storage_policy_revisions (policy_id,revision,name,requirements)
			VALUES ($1,$2,$3,$4)`, policy.ID, policy.Revision, policy.Name, policy.Requirements); err != nil {
			return err
		}
		return auditStoragePolicy(ctx, tx, actor, policy.ID, action)
	})
	return policy, err
}

func (s *Service) ArchiveVMStoragePolicy(ctx context.Context, actor auth.User, id string, revision int64) error {
	if !agent.ValidID(id) || revision <= 0 {
		return ErrInvalid
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE vm_storage_policies SET archived_at=now()
			WHERE id=$1 AND organization_id=$2 AND revision=$3 AND archived_at IS NULL`, id, actor.OrganizationID, revision)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrConflict
		}
		return auditStoragePolicy(ctx, tx, actor, id, "storage.policy.archive")
	})
}

func auditStoragePolicy(ctx context.Context, tx pgx.Tx, actor auth.User, id, action string) error {
	_, err := tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
		VALUES ($1,$2,$3,$4,'applied')`, actor.OrganizationID, actor.ID, id, action)
	return err
}

func storagePolicyWriteError(err error) error {
	var constraint *pgconn.PgError
	if errors.Is(err, pgx.ErrNoRows) || (errors.As(err, &constraint) && constraint.Code == "23505") {
		return ErrConflict
	}
	return err
}

// bindVMStoragePolicy keeps a submitted job's exact choice on a retry while
// preserving the caller's original pool selection for the request comparison.
func bindVMStoragePolicy(ctx context.Context, tx pgx.Tx, actor auth.User, host, id, kind string, request *agent.VMRequest) error {
	if request.StoragePolicyID == "" {
		return nil
	}
	if err := lockVMStorageRequest(ctx, tx, id); err != nil {
		return err
	}
	var prior json.RawMessage
	err := tx.QueryRow(ctx, `SELECT request FROM jobs WHERE id=$1 AND host_id=$2 AND kind=$3
		AND organization_id=$4 AND actor_id=$5`, id, host, kind, actor.OrganizationID, actor.ID).Scan(&prior)
	if err == nil {
		var saved agent.VMRequest
		if err := json.Unmarshal(prior, &saved); err != nil {
			return err
		}
		if saved.StoragePolicyID != request.StoragePolicyID || saved.StoragePolicyRevision != request.StoragePolicyRevision ||
			saved.ZFSPoolGUID != request.ZFSPoolGUID || saved.StoragePlacement == nil {
			return ErrConflict
		}
		request.StoragePlacement = saved.StoragePlacement
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	policy, err := readVMStoragePolicy(ctx, tx, actor.OrganizationID, request.StoragePolicyID, request.StoragePolicyRevision)
	if err != nil {
		return err
	}
	pools, err := vmStoragePools(ctx, tx, host, true)
	if err != nil {
		return err
	}
	pool, code := policy.Requirements.SelectPool(pools, request.ZFSPoolGUID, request.DiskGiB<<30)
	if code != "" {
		return agent.VMError{Code: code}
	}
	request.StoragePlacement = policy.placement(pool.GUID)
	return nil
}

func lockVMStorageRequest(ctx context.Context, tx pgx.Tx, id string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 508235390))`, id)
	return err
}

func readVMStoragePolicy(ctx context.Context, tx pgx.Tx, organization, id string, revision int64) (VMStoragePolicy, error) {
	policy := VMStoragePolicy{ID: id}
	err := tx.QueryRow(ctx, `SELECT version.revision,version.name,version.requirements
		FROM vm_storage_policies policy JOIN vm_storage_policy_revisions version
			ON version.policy_id=policy.id AND version.revision=policy.revision
		WHERE policy.id=$1 AND policy.organization_id=$2 AND policy.archived_at IS NULL FOR SHARE OF policy`,
		id, organization).Scan(&policy.Revision, &policy.Name, &policy.Requirements)
	if errors.Is(err, pgx.ErrNoRows) {
		return VMStoragePolicy{}, agent.VMError{Code: "vm_storage_policy_missing"}
	}
	if err != nil {
		return VMStoragePolicy{}, err
	}
	if revision != 0 && policy.Revision != revision {
		return VMStoragePolicy{}, agent.VMError{Code: "vm_storage_policy_changed"}
	}
	return policy, nil
}

func vmStoragePools(ctx context.Context, tx pgx.Tx, host string, creating bool) ([]storage.ZFSPool, error) {
	var pools []storage.ZFSPool
	err := tx.QueryRow(ctx, `SELECT COALESCE(capabilities#>'{zfs,pools}','[]'::jsonb) FROM host_connections
		WHERE id=$1 AND status='reachable' AND capabilities @> '{"zfs":{"state":"available","vmPolicies":true}}'::jsonb
		AND (NOT $2::boolean OR capabilities @> '{"vmCreate":true}'::jsonb)`, host, creating).Scan(&pools)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, agent.VMError{Code: storage.VMStoragePoolUnavailable}
	}
	return pools, err
}

func (p VMStoragePolicy) placement(guid string) *agent.VMStoragePlacement {
	return &agent.VMStoragePlacement{PoolGUID: guid, Policy: compute.StoragePolicyAssignment{
		ID: p.ID, Revision: p.Revision, Name: p.Name, Constraints: p.Requirements.VMStorageConstraints,
	}}
}
