package inventory

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/compute-engine"
)

const hiddenISOPageSize = 50

type HiddenISO struct {
	File     compute.ExternalISO `json:"file"`
	HiddenAt time.Time           `json:"hiddenAt"`
}

type HiddenISOPage struct {
	Files []HiddenISO `json:"files"`
	Next  string      `json:"next,omitempty"`
}

func (s *Service) ListHiddenISOs(ctx context.Context, org, host, after string) (HiddenISOPage, error) {
	var page HiddenISOPage
	if !agent.ValidID(host) || (after != "" && !compute.ValidMediaDigest(after)) {
		return page, agent.VMError{Code: "iso_library_invalid"}
	}
	if err := requireISOLibraryHost(ctx, s.db, org, host); err != nil {
		return page, err
	}
	rows, err := s.db.Query(ctx, `SELECT store_id,relative_path,revision,hidden_at FROM hidden_external_isos
		WHERE organization_id=$1 AND host_id=$2 AND revision>$3 ORDER BY revision LIMIT $4`, org, host, after, hiddenISOPageSize+1)
	if err != nil {
		return page, err
	}
	page.Files, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (HiddenISO, error) {
		var item HiddenISO
		err := row.Scan(&item.File.Store, &item.File.Path, &item.File.Revision, &item.HiddenAt)
		return item, err
	})
	if len(page.Files) > hiddenISOPageSize {
		page.Files = page.Files[:hiddenISOPageSize]
		page.Next = page.Files[hiddenISOPageSize-1].File.Revision
	}
	return page, err
}

func (s *Service) SetExternalISOHidden(ctx context.Context, actor auth.User, host string, files []compute.ExternalISO, hidden bool) (int64, error) {
	if !agent.ValidID(host) || !canChangeISOVisibility(files) {
		return 0, agent.VMError{Code: "iso_external_selection"}
	}
	if hidden {
		client, agentID, err := s.connectAgent(ctx, s.db, actor.OrganizationID, host)
		if err != nil {
			return 0, err
		}
		defer client.Close()
		for _, file := range files {
			if _, err := client.BrowseISO(ctx, agentID, compute.ISOLibraryRequest{Reference: file}); err != nil {
				return 0, err
			}
		}
	}
	var changed int64
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := requireISOLibraryHost(ctx, tx, actor.OrganizationID, host); err != nil {
			return err
		}
		if err := jobs.LockMediaSubmissions(ctx, tx, host); err != nil {
			return err
		}
		for _, file := range files {
			var command pgconn.CommandTag
			var err error
			if hidden {
				command, err = tx.Exec(ctx, `INSERT INTO hidden_external_isos
					(organization_id,host_id,store_id,relative_path,revision) VALUES ($1,$2,$3,$4,$5)
					ON CONFLICT (host_id,revision) DO NOTHING`, actor.OrganizationID, host, file.Store, file.Path, file.Revision)
			} else {
				command, err = tx.Exec(ctx, `DELETE FROM hidden_external_isos
					WHERE organization_id=$1 AND host_id=$2 AND store_id=$3 AND relative_path=$4 AND revision=$5`,
					actor.OrganizationID, host, file.Store, file.Path, file.Revision)
			}
			if err != nil {
				return err
			}
			changed += command.RowsAffected()
		}
		if changed == 0 {
			return nil
		}
		action := "iso.library.restore"
		if hidden {
			action = "iso.library.hide"
		}
		_, err := tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,$4,$5)`, actor.OrganizationID, actor.ID, host, action, fmt.Sprint(changed))
		return err
	})
	return changed, err
}

func canChangeISOVisibility(files []compute.ExternalISO) bool {
	if len(files) == 0 || len(files) > 30 {
		return false
	}
	revisions := make(map[string]bool, len(files))
	for _, file := range files {
		if !file.Valid() || file.Removable() || revisions[file.Revision] {
			return false
		}
		revisions[file.Revision] = true
	}
	return true
}

func requireISOLibraryHost(ctx context.Context, db agentQueryer, org, host string) error {
	var id string
	err := db.QueryRow(ctx, "SELECT id::text FROM host_connections WHERE id=$1 AND organization_id=$2", host, org).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return agent.VMError{Code: "host_not_found"}
	}
	return err
}

func (s *Service) visibleISOs(ctx context.Context, org, host string, result compute.ISOLibraryResult) (compute.ISOLibraryResult, error) {
	if result.File != nil {
		if err := jobs.CheckExternalISOVisible(ctx, s.db, org, host, result.File.ISO); err != nil {
			return compute.ISOLibraryResult{}, err
		}
		return result, nil
	}
	var revisions []string
	for _, item := range result.Entries {
		if !item.Directory && !item.ISO.Removable() {
			revisions = append(revisions, item.ISO.Revision)
		}
	}
	if len(revisions) == 0 {
		return result, nil
	}
	rows, err := s.db.Query(ctx, `SELECT store_id,relative_path,revision FROM hidden_external_isos
		WHERE organization_id=$1 AND host_id=$2 AND revision=ANY($3::text[])`, org, host, revisions)
	if err != nil {
		return compute.ISOLibraryResult{}, err
	}
	defer rows.Close()
	hide := make(map[compute.ExternalISO]bool)
	for rows.Next() {
		var ref compute.ExternalISO
		if err := rows.Scan(&ref.Store, &ref.Path, &ref.Revision); err != nil {
			return compute.ISOLibraryResult{}, err
		}
		hide[ref] = true
	}
	if err := rows.Err(); err != nil {
		return compute.ISOLibraryResult{}, err
	}
	result.Entries = slices.DeleteFunc(result.Entries, func(item compute.ISOEntry) bool { return hide[item.ISO] })
	return result, nil
}
