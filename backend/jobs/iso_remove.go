package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
)

const DeleteISO = "iso.delete"

var ErrISODeleteResume = errors.New("ISO deletion is not awaiting recovery")

type DeleteISOOperation func(context.Context, pgx.Tx, string, string, compute.ExternalISO) (agent.ISODeleteResult, error)

type ISODeleteInput struct {
	ID   string              `json:"id"`
	File compute.ExternalISO `json:"file"`
}

func (s *Service) SubmitDeleteISOs(ctx context.Context, actor auth.User, host string, items []ISODeleteInput) ([]Job, error) {
	if !agent.ValidID(host) || len(items) == 0 || len(items) > 30 {
		return nil, ErrInvalid
	}
	names, ids := make(map[string]bool, len(items)), make(map[string]bool, len(items))
	for _, item := range items {
		if !agent.ValidID(item.ID) || !item.File.Removable() || names[item.File.Path] || ids[item.ID] {
			return nil, ErrInvalid
		}
		names[item.File.Path], ids[item.ID] = true, true
	}
	result := make([]Job, 0, len(items))
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireHost(ctx, tx, actor.OrganizationID, host); err != nil {
			return err
		}
		var supported bool
		if err := tx.QueryRow(ctx, `SELECT capabilities @> '{"isoDelete":true}' FROM host_connections
			WHERE id=$1 AND organization_id=$2`, host, actor.OrganizationID).Scan(&supported); err != nil {
			return err
		}
		if !supported || s.deleteISO == nil {
			return agent.VMError{Code: "iso_delete_unavailable"}
		}
		for _, item := range items {
			job, _, err := enqueue(ctx, tx, actor, host, item.ID, DeleteISO, item.File)
			if err != nil {
				return err
			}
			result = append(result, job)
		}
		return nil
	})
	return result, err
}

func (s *Service) ResumeDeleteISO(ctx context.Context, actor auth.User, id string) error {
	if !agent.ValidID(id) {
		return ErrNotFound
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var status string
		err := tx.QueryRow(ctx, `SELECT status FROM jobs WHERE id=$1 AND organization_id=$2 AND kind=$3 FOR UPDATE`,
			id, actor.OrganizationID, DeleteISO).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if status != "recovery_required" {
			return ErrISODeleteResume
		}
		if _, err := tx.Exec(ctx, `UPDATE jobs SET status='queued',error_code='',attempts=0,finished_at=NULL,available_at=now() WHERE id=$1`, id); err != nil {
			return err
		}
		if err := event(ctx, tx, id, "queued", ""); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,'iso.delete.resume','queued')`, actor.OrganizationID, actor.ID, id)
		return err
	})
}

func (s *Service) runDeleteISO(ctx context.Context, job Job) (agent.ISODeleteResult, error) {
	var ref compute.ExternalISO
	if err := json.Unmarshal(job.Request, &ref); err != nil || !ref.Removable() {
		return agent.ISODeleteResult{}, agent.VMError{Code: "iso_library_invalid"}
	}
	if s.deleteISO == nil {
		return agent.ISODeleteResult{}, agent.VMError{Code: "iso_delete_unavailable"}
	}
	work, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	var result agent.ISODeleteResult
	err := pgx.BeginFunc(work, s.db, func(tx pgx.Tx) error {
		if err := lockMediaSubmissions(work, tx, job.HostID); err != nil {
			return err
		}
		inUse, err := jobsUsingLibraryISO(work, tx, job.HostID, ref.Path)
		if err != nil {
			return err
		}
		if inUse {
			return agent.VMError{Code: "iso_delete_in_use"}
		}
		result, err = s.deleteISO(work, tx, job.OrganizationID, job.HostID, ref)
		return err
	})
	return result, err
}

func jobsUsingLibraryISO(ctx context.Context, tx pgx.Tx, host, name string) (bool, error) {
	var inUse bool
	err := tx.QueryRow(ctx, `WITH aliases AS (
		SELECT h.id FROM host_connections target JOIN host_connections h ON h.agent_id=target.agent_id WHERE target.id=$1
	)
	SELECT EXISTS(SELECT 1 FROM jobs j WHERE j.status IN ('queued','running','retrying','recovery_required') AND (
		(j.host_id IN (SELECT id FROM aliases) AND
			((j.kind='vm.create' AND (j.request->>'iso'=$2 OR j.request#>>'{externalISO,store}'<>''))
			OR (j.kind='vm.create-with-media' AND j.request#>>'{installation,name}'=$2)
			OR (j.kind='iso.download' AND j.request->>'name'=$2)
			OR (j.kind='vm.finish-installation' AND
				(j.request#>>'{media,name}'=$2 OR j.request#>>'{media,external,store}'<>''))))
		OR (j.kind='vm.create-with-media' AND j.request#>>'{peer,hostId}' IN (SELECT id::text FROM aliases))
	))`, host, name).Scan(&inUse)
	return inUse, err
}
