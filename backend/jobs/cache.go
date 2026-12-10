package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/media"
)

// LockMediaSubmissions serializes ISO catalog changes, cleanup and job submissions on a node.
func LockMediaSubmissions(ctx context.Context, tx pgx.Tx, hostIDs ...string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('bbhyper-media:' || agent_id::text,0))
		FROM (SELECT DISTINCT agent_id FROM host_connections WHERE id=ANY($1::uuid[]) ORDER BY agent_id) AS agents`, hostIDs)
	return err
}

func queueISOCleanup(ctx context.Context, tx pgx.Tx, job Job) error {
	var request FinishInstallationRequest
	if err := json.Unmarshal(job.Request, &request); err != nil {
		return err
	}
	if !request.Media.Temporary {
		return nil
	}
	if request.KeepISO {
		return event(ctx, tx, job.ID, "iso_cache_pinned", "")
	}
	var source media.Result
	err := tx.QueryRow(ctx, `SELECT installation_media FROM jobs
		WHERE id=$1 AND host_id=$2 AND organization_id=$3 AND kind=$4 AND installation_media IS NOT NULL`,
		request.VMID, job.HostID, job.OrganizationID, CreateVMWithMedia).Scan(&source)
	ref := media.CacheReference{ID: source.CacheID, SHA256: source.SHA256, StorageID: source.StorageID}
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (!ref.Valid() || !source.Verified ||
		source.Policy != media.Temporary || source.Name != request.Media.Name || ref.SHA256 != request.Media.SHA256 ||
		ref.StorageID != request.Media.StorageID)) {
		return event(ctx, tx, job.ID, "iso_cache_retained", "")
	}
	if err != nil {
		return err
	}
	return registerISOCleanup(ctx, tx, job.ID, request.VMID, ref)
}

func queueUbuntuISOCleanup(ctx context.Context, tx pgx.Tx, job Job) error {
	if job.InstallationMedia == nil || !job.InstallationMedia.Verified {
		return ErrConflict
	}
	if job.InstallationMedia.Policy != media.Temporary {
		return nil
	}
	ref := media.CacheReference{ID: job.InstallationMedia.CacheID, SHA256: job.InstallationMedia.SHA256, StorageID: job.InstallationMedia.StorageID}
	if !ref.Valid() {
		return event(ctx, tx, job.ID, "iso_cache_retained", "")
	}
	return registerISOCleanup(ctx, tx, job.ID, job.ID, ref)
}

func registerISOCleanup(ctx context.Context, tx pgx.Tx, jobID, vmID string, ref media.CacheReference) error {
	if _, err := tx.Exec(ctx, `INSERT INTO iso_cleanup_candidates (job_id,vm_id,cache_id,sha256,storage_id)
		VALUES ($1,$2,$3,$4,NULLIF($5,'')::uuid) ON CONFLICT (job_id) DO NOTHING`, jobID, vmID, ref.ID, ref.SHA256, ref.StorageID); err != nil {
		return err
	}
	return event(ctx, tx, jobID, "iso_cleanup_pending", "")
}

func (s *Service) RunISOCleanup(ctx context.Context, log *slog.Logger) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		work, cancel := context.WithTimeout(ctx, 12*time.Second)
		processed, err := s.cleanupNextISO(work)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Error("process ISO cleanup", "error", err.Error())
		}
		if processed && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

func (s *Service) cleanupNextISO(ctx context.Context) (bool, error) {
	var processed bool
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var jobID, organizationID, hostID, vmID string
		var ref media.CacheReference
		err := tx.QueryRow(ctx, `SELECT c.job_id::text,j.organization_id::text,j.host_id::text,c.vm_id::text,c.cache_id::text,c.sha256,COALESCE(c.storage_id::text,'')
			FROM iso_cleanup_candidates c JOIN jobs j ON j.id=c.job_id
			WHERE c.disposition='pending' AND c.available_at<=now()
			ORDER BY c.available_at,c.job_id LIMIT 1 FOR UPDATE OF c SKIP LOCKED`).
			Scan(&jobID, &organizationID, &hostID, &vmID, &ref.ID, &ref.SHA256, &ref.StorageID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		processed = true
		if err := LockMediaSubmissions(ctx, tx, hostID); err != nil {
			return err
		}
		inUse, err := jobsUsingISO(ctx, tx, hostID, ref.SHA256)
		if err != nil {
			return err
		}
		if inUse {
			return deferISOCleanup(ctx, tx, jobID)
		}
		remote, cancel := context.WithTimeout(ctx, 7*time.Second)
		defer cancel()
		result, err := s.cleanupISO(remote, tx, organizationID, hostID, vmID, ref)
		if err != nil || result == media.CacheInUse {
			return deferISOCleanup(ctx, tx, jobID)
		}
		state := "iso_cache_released"
		switch result {
		case media.CacheRemoved, media.CacheAbsent:
		case media.CacheRetained:
			state = "iso_cache_retained"
		default:
			return deferISOCleanup(ctx, tx, jobID)
		}
		if _, err := tx.Exec(ctx, "UPDATE iso_cleanup_candidates SET disposition=$2 WHERE job_id=$1", jobID, result); err != nil {
			return err
		}
		return event(ctx, tx, jobID, state, "")
	})
	return processed, err
}

func jobsUsingISO(ctx context.Context, tx pgx.Tx, hostID, digest string) (bool, error) {
	var inUse bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1
		FROM host_connections target JOIN host_connections h ON h.agent_id=target.agent_id
		JOIN jobs j ON j.host_id=h.id WHERE target.id=$1
		AND j.status IN ('queued','running','retrying','recovery_required') AND
		((j.kind IN ('vm.create-with-media','iso.download') AND
		  (CASE WHEN j.kind='vm.create-with-media' THEN j.request#>>'{installation,sha256}'
		   ELSE j.request->>'sha256' END)=$2)
		 OR (j.kind='vm.create-with-media' AND j.request ? 'peer' AND j.installation_media->>'sha256'=$2)
		 OR (j.kind='vm.finish-installation' AND j.request @> '{"keepISO":true}'
		  AND j.request#>>'{media,sha256}'=$2)))`, hostID, digest).Scan(&inUse)
	return inUse, err
}

func deferISOCleanup(ctx context.Context, tx pgx.Tx, jobID string) error {
	_, err := tx.Exec(ctx, "UPDATE iso_cleanup_candidates SET available_at=now()+interval '30 seconds' WHERE job_id=$1", jobID)
	return err
}
