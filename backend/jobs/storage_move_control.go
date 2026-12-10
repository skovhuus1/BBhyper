package jobs

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
)

var errStorageMoveCanceled = errors.New("the live system disk move was canceled")
var ErrStorageMoveCannotCancel = errors.New("the live system disk move cannot be canceled")

func (s *Service) CancelLiveVMStorageMove(ctx context.Context, actor auth.User, id string) error {
	if !agent.ValidID(id) {
		return ErrNotFound
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var status string
		var requested, committed bool
		err := tx.QueryRow(ctx, `SELECT status, storage_move_cancel_requested, COALESCE(result ?| ARRAY['sourceSealGuid','fileMove'],false)
			FROM jobs WHERE id=$1 AND organization_id=$2 AND kind=$3 AND request->>'live'='true' FOR UPDATE`,
			id, actor.OrganizationID, MoveVMStorage).Scan(&status, &requested, &committed)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrNotFound
		case err != nil:
			return err
		case status == "canceled":
			return nil
		case committed || status == "completed" || status == "failed":
			return ErrStorageMoveCannotCancel
		case requested:
			return nil
		}
		// A running worker owns its lease. It will poll the same host operation
		// again and reconcile cancellation with the host's confirmed result.
		if _, err := tx.Exec(ctx, `UPDATE jobs SET storage_move_cancel_requested=true,
			status=CASE WHEN status='running' THEN status ELSE 'queued' END,
			finished_at=NULL,available_at=now(),attempts=CASE WHEN status='running' THEN attempts ELSE 0 END
			WHERE id=$1`, id); err != nil {
			return err
		}
		if err := event(ctx, tx, id, "cancel_requested", ""); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,'vm.storage.move.cancel','requested')`, actor.OrganizationID, actor.ID, id)
		return err
	})
}

func (s *Service) recordStorageMoveCutover(ctx context.Context, id string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		return recordStorageMoveCutover(ctx, tx, id)
	})
}

func recordStorageMoveCutover(ctx context.Context, tx pgx.Tx, id string) error {
	tag, err := tx.Exec(ctx, `UPDATE jobs SET storage_move_cancel_requested=false WHERE id=$1 AND storage_move_cancel_requested`, id)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	return event(ctx, tx, id, "cancel_rejected", "vm_storage_live_cancel_committed")
}
