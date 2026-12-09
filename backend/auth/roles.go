package auth

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

const ManageRolesPermission = "roles.manage"

var (
	ErrRoleNotFound = errors.New("custom role not found")
	ErrRoleExists   = errors.New("role name already in use")
	ErrRoleChanged  = errors.New("custom role changed")
	ErrRoleInUse    = errors.New("custom role is assigned to users")
)

type SaveCustomRoleInput struct {
	Name        string   `json:"name"`
	Permissions []string `json:"permissions"`
	Revision    int      `json:"revision,omitempty"`
}

func (s *Service) SaveCustomRole(ctx context.Context, actor User, id string, input SaveCustomRoleInput) (DirectoryRole, error) {
	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" || len(input.Name) > 120 || strings.ContainsFunc(input.Name, unicode.IsControl) ||
		input.Permissions == nil || len(input.Permissions) > 512 || slices.Contains(input.Permissions, ManageRolesPermission) {
		return DirectoryRole{}, ErrInput
	}
	if id == "" && input.Revision != 0 || id != "" && !validRoleVersion(id, input.Revision) {
		return DirectoryRole{}, ErrInput
	}
	permissions := slices.Clone(input.Permissions)
	slices.Sort(permissions)
	permissions = slices.Compact(permissions)
	role := DirectoryRole{ID: id, Name: input.Name, Permissions: permissions, Custom: true}

	err := s.withAdministration(ctx, actor, ManageRolesPermission, func(tx pgx.Tx) error {
		var valid int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM permissions WHERE id=ANY($1)`, permissions).Scan(&valid); err != nil {
			return err
		}
		if valid != len(permissions) {
			return ErrInput
		}
		var systemName bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM roles
			WHERE organization_id IS NULL AND lower(name)=lower($1))`, role.Name).Scan(&systemName); err != nil {
			return err
		}
		if systemName {
			return ErrRoleExists
		}
		action := "auth.role.create"
		if id == "" {
			if err := tx.QueryRow(ctx, `INSERT INTO roles (id,name,organization_id)
				VALUES (gen_random_uuid()::text,$1,$2) RETURNING id,revision`, role.Name, actor.OrganizationID).
				Scan(&role.ID, &role.Revision); err != nil {
				return roleWriteError(err)
			}
		} else {
			if err := lockCustomRole(ctx, tx, actor.OrganizationID, id, input.Revision); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `UPDATE roles SET name=$2,revision=revision+1 WHERE id=$1 RETURNING revision`,
				id, role.Name).Scan(&role.Revision); err != nil {
				return roleWriteError(err)
			}
			action = "auth.role.update"
		}
		if _, err := tx.Exec(ctx, "DELETE FROM role_permissions WHERE role_id=$1", role.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO role_permissions (role_id,permission_id)
			SELECT $1,id FROM unnest($2::text[]) AS p(id)`, role.ID, permissions); err != nil {
			return err
		}
		return accountAudit(ctx, tx, actor, role.ID, action)
	})
	return role, err
}

func (s *Service) DeleteCustomRole(ctx context.Context, actor User, id string, revision int) error {
	if !validRoleVersion(id, revision) {
		return ErrInput
	}
	return s.withAdministration(ctx, actor, ManageRolesPermission, func(tx pgx.Tx) error {
		if err := lockCustomRole(ctx, tx, actor.OrganizationID, id, revision); err != nil {
			return err
		}
		var used bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM role_assignments WHERE role_id=$1)", id).Scan(&used); err != nil {
			return err
		}
		if used {
			return ErrRoleInUse
		}
		if _, err := tx.Exec(ctx, "DELETE FROM role_permissions WHERE role_id=$1", id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM roles WHERE id=$1", id); err != nil {
			return roleWriteError(err)
		}
		return accountAudit(ctx, tx, actor, id, "auth.role.delete")
	})
}

func validRoleVersion(id string, revision int) bool {
	var uuid pgtype.UUID
	return revision > 0 && len(id) == 36 && uuid.Scan(id) == nil && uuid.Valid
}

func lockCustomRole(ctx context.Context, tx pgx.Tx, org, id string, revision int) error {
	var current int
	err := tx.QueryRow(ctx, "SELECT revision FROM roles WHERE organization_id=$1 AND id=$2 FOR UPDATE", org, id).Scan(&current)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ErrRoleNotFound
	case err != nil:
		return err
	case current != revision:
		return ErrRoleChanged
	default:
		return nil
	}
}

func roleWriteError(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch pg.Code {
		case "23505":
			return ErrRoleExists
		case "23503":
			return ErrRoleInUse
		}
	}
	return err
}
