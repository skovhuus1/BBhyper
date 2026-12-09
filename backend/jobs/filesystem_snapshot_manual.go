package jobs

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
)

func (s *Service) SubmitManualFilesystemSnapshot(ctx context.Context, actor auth.User, host, vm, id string) (Job, error) {
	if !agent.ValidID(host) || !agent.ValidID(vm) || !agent.ValidID(id) {
		return Job{}, ErrInvalid
	}
	// Use a per-VM group outside its scheduled retention plan. Retain every
	// manual generation supported by the QCOW2 snapshot table.
	input := compute.FilesystemSnapshotRequest{VMID: vm, PlanID: vm, Keep: compute.MaxFilesystemSnapshotGenerations}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		allowed, err := organizationPermission(ctx, tx, actor.OrganizationID, actor.ID, CreateBackupPermission)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrFilesystemSnapshotPermission
		}
		if err := requireHost(ctx, tx, actor.OrganizationID, host); err != nil {
			return err
		}
		if err := lockVMStorageRequest(ctx, tx, id); err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `SELECT `+columns+` FROM jobs WHERE organization_id=$1 AND id=$2`,
			actor.OrganizationID, id).Scan(job.destinations()...)
		if err == nil {
			var saved compute.FilesystemSnapshotRequest
			if job.Kind != FilesystemSnapshot || job.HostID != host || job.ActorID != actor.ID ||
				json.Unmarshal(job.Request, &saved) != nil || !saved.Valid() ||
				saved.VMID != vm || saved.PlanID != input.PlanID || saved.Keep != input.Keep {
				return ErrConflict
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if _, outcome, err := queueFilesystemSnapshot(ctx, tx, actor, host, id, input); err != nil {
			return err
		} else if outcome != "queued" {
			return agent.VMError{Code: outcome}
		}
		return tx.QueryRow(ctx, `SELECT `+columns+` FROM jobs WHERE organization_id=$1 AND id=$2`,
			actor.OrganizationID, id).Scan(job.destinations()...)
	})
	return job, err
}
