package api

import (
	"errors"
	"github.com/jackc/pgx/v5"
	"net/http"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/backup-engine"
)

func (s *Server) authorizeNamespace(w http.ResponseWriter, r *http.Request, permission string) (auth.User, bool) {
	user, ok := s.authorize(w, r, "")
	if !ok || user.Can(permission) {
		return user, ok
	}
	host, repo := r.PathValue("id"), r.PathValue("repository")
	allowed, err := jobs.NamespaceAccess(r.Context(), s.db, user, host, repo, permission == jobs.RetainBackupsPermission)
	if err != nil {
		s.internalError(w, "check backup scope", err)
		return auth.User{}, false
	}
	if !allowed {
		writeError(w, 403, "permission_denied", "Backup namespace access required.")
		return auth.User{}, false
	}
	return user, true
}

type namespaceMember struct {
	Host       string `json:"hostId"`
	Repository string `json:"repositoryId"`
	User       string `json:"userId"`
	Level      string `json:"level"`
	Name       string `json:"name,omitempty"`
}

func (s *Server) namespaceMembers(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authorize(w, r, "")
	if !ok {
		return
	}
	admin := actor.Can(auth.ManageRolesPermission) && actor.Can(jobs.RetainBackupsPermission) && actor.Can(backupReadPermission)
	if r.Method == "GET" {
		rows, err := s.db.Query(r.Context(), `SELECT host_id::text,repository_id::text,user_id::text,access_level,repository_name
 FROM backup_namespace_members WHERE organization_id=$1 AND (user_id=$2 OR $3) ORDER BY 1,2,3`, actor.OrganizationID, actor.ID, admin)
		if err != nil {
			s.internalError(w, "list backup scopes", err)
			return
		}
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[namespaceMember])
		if err != nil {
			s.internalError(w, "list backup scopes", err)
			return
		}
		if list == nil {
			list = []namespaceMember{}
		}
		writeJSON(w, 200, list)
		return
	}
	if !admin {
		writeError(w, 403, "permission_denied", "Backup scope administration required.")
		return
	}
	var input namespaceMember
	if !decodeBody(w, r, &input, 4096) {
		return
	}
	if !agent.ValidID(input.Host) || !agent.ValidID(input.User) || !backup.ValidID(input.Repository) ||
		(input.Level != "reader" && input.Level != "retention" && input.Level != "none") {
		writeError(w, 400, "invalid_namespace", "Provide a host, repository, account and access level.")
		return
	}
	if input.Level != "none" {
		catalog, err := s.inventory.BackupCatalog(r.Context(), actor.OrganizationID, input.Host, backup.CatalogQuery{})
		if err != nil {
			writeError(w, 503, "backup_catalog_unavailable", "Cannot confirm the namespace.")
			return
		}
		found := false
		for _, repo := range catalog.Repositories {
			if repo.ID == input.Repository {
				input.Name = repo.Name
				found = true
				break
			}
		}
		if !found {
			writeError(w, 404, "backup_catalog_missing", "Unknown repository.")
			return
		}
	}
	ctx := r.Context()
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users u JOIN host_connections h ON h.organization_id=u.organization_id
 WHERE u.organization_id=$1 AND u.id=$2 AND h.id=$3 AND (u.disabled_at IS NULL OR $4))`,
			actor.OrganizationID, input.User, input.Host, input.Level == "none").Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return pgx.ErrNoRows
		}
		var err error
		if input.Level == "none" {
			_, err = tx.Exec(ctx, "DELETE FROM backup_namespace_members WHERE organization_id=$1 AND host_id=$2 AND repository_id=$3 AND user_id=$4", actor.OrganizationID, input.Host, input.Repository, input.User)
		} else {
			_, err = tx.Exec(ctx, `INSERT INTO backup_namespace_members(organization_id,host_id,repository_id,user_id,access_level,repository_name)
 VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(organization_id,host_id,repository_id,user_id)
 DO UPDATE SET access_level=excluded.access_level, repository_name=excluded.repository_name`, actor.OrganizationID, input.Host, input.Repository, input.User, input.Level, input.Name)
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs(organization_id,actor_id,subject_id,action,result) VALUES($1,$2,$3,$4,'applied')`,
			actor.OrganizationID, actor.ID, input.User, "backup.namespace."+input.Level+"."+input.Host+"."+input.Repository)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 404, "not_found", "Account or host not found.")
		return
	}
	if err != nil {
		s.internalError(w, "save backup scope", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
