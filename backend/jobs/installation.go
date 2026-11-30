package jobs

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
)

type FinishInstallationRequest struct {
	VMID  string                `json:"vmId"`
	Name  string                `json:"name"`
	Media compute.ISOAttachment `json:"media"`
}

func (s *Service) SubmitFinishInstallation(ctx context.Context, actor auth.User, hostID, jobID, vmID string, attachment compute.ISOAttachment) (Job, error) {
	if !agent.ValidID(hostID) || !agent.ValidID(jobID) || !agent.ValidID(vmID) || !attachment.Valid() {
		return Job{}, ErrInvalid
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		input := FinishInstallationRequest{VMID: vmID, Media: attachment}
		err := tx.QueryRow(ctx, `SELECT r.observed_state->>'name'
			FROM host_resources r JOIN host_connections h ON h.id=r.host_id
			WHERE h.organization_id=$1 AND h.id=$2 AND r.kind='vm' AND r.external_id=$3 AND r.present`,
			actor.OrganizationID, hostID, vmID).Scan(&input.Name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		job, _, err = enqueue(ctx, tx, actor, hostID, jobID, FinishInstallation, input)
		return err
	})
	return job, err
}
