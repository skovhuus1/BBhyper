package auth

import (
	"context"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

type InventoryAccess struct {
	Unavailable bool     `json:"unavailable,omitempty"`
	Kind        string   `json:"kind"`
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Direct      []string `json:"direct"`
	Inherited   []string `json:"inherited"`
}

type InventoryGrant struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Role  string `json:"role"`
	Grant *bool  `json:"grant"`
}

// Only the inventory.read capability is consumed by this projection.
// Never copy permissions inherited on a child into the global user session.
func (s *Service) InventoryAccess(ctx context.Context, actor User, target string) ([]InventoryAccess, error) {
	var uid pgtype.UUID
	if uid.Scan(target) != nil {
		return nil, ErrInput
	}
	admin := target != actor.ID
	if admin && (!actor.Can(ReadUsersPermission) || !actor.Can("inventory.read")) {
		return nil, ErrAccountDenied
	}
	var active bool
	err := s.db.QueryRow(ctx, `SELECT disabled_at IS NULL FROM users WHERE id=$1 AND organization_id=$2`, target, actor.OrganizationID).Scan(&active)
	if err == pgx.ErrNoRows {
		return nil, ErrAccountNotFound
	}
	if err != nil {
		return nil, err
	}
	if !active {
		return []InventoryAccess{}, nil
	}
	rows, err := s.db.Query(ctx, `WITH grants AS (
 SELECT a.role_id,a.scope_kind,a.scope_id FROM role_assignments a
 JOIN users u ON a.user_id=u.id AND u.disabled_at IS NULL
 JOIN role_permissions p ON p.role_id=a.role_id AND p.permission_id='inventory.read'
 WHERE a.user_id=$1 AND u.organization_id=$2
 )
 SELECT s.kind,s.id::text,s.label,
 ARRAY(SELECT role_id FROM grants WHERE scope_kind=s.kind AND scope_id=s.id ORDER BY role_id),
 ARRAY(SELECT DISTINCT role_id FROM grants WHERE
 (scope_kind='organization' AND scope_id=s.org) OR
 (scope_kind='datacenter' AND scope_id=s.dc AND s.kind<>'datacenter') OR
 (scope_kind='cluster' AND scope_id=s.cluster AND s.kind<>'cluster') OR
 (scope_kind='host' AND scope_id=s.host AND s.kind<>'host') ORDER BY role_id)
 ,false AS unavailable
 FROM inventory_scopes s WHERE s.org=$2
 UNION ALL
 SELECT a.scope_kind,a.scope_id::text,'',array_agg(a.role_id ORDER BY a.role_id),ARRAY[]::text[],true
 FROM grants a WHERE $3::boolean AND a.scope_kind IN ('datacenter','cluster','host','vm','container','storage','backup-server')
 AND NOT EXISTS (SELECT 1 FROM inventory_scopes s WHERE s.org=$2 AND s.kind=a.scope_kind AND s.id=a.scope_id)
 GROUP BY a.scope_kind,a.scope_id
 ORDER BY 1,3,2`, target, actor.OrganizationID, admin)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []InventoryAccess{}
	for rows.Next() {
		var item InventoryAccess
		if err := rows.Scan(&item.Kind, &item.ID, &item.Name, &item.Direct, &item.Inherited, &item.Unavailable); err != nil {
			return nil, err
		}
		if admin || len(item.Direct)+len(item.Inherited) > 0 {
			result = append(result, item)
		}
	}
	return result, rows.Err()
}

func (s *Service) ChangeInventoryGrant(ctx context.Context, actor User, target string, g InventoryGrant) error {
	var uuid pgtype.UUID
	if uuid.Scan(target) != nil || uuid.Scan(g.ID) != nil || g.Grant == nil || g.Kind == "organization" || g.Role == "" {
		return ErrInput
	}
	return s.withAdministration(ctx, actor, ManageUsersPermission, func(tx pgx.Tx) error {
		var permitted bool
		err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users u
 JOIN roles r ON r.id=$5 AND r.organization_id IS NULL
 JOIN role_permissions p ON p.role_id=r.id AND p.permission_id='inventory.read'
 WHERE u.organization_id=$1 AND u.id=$2 AND u.disabled_at IS NULL AND u.id<>$6
 AND (EXISTS(SELECT 1 FROM inventory_scopes s WHERE s.org=$1 AND s.kind=$3 AND s.id=$4)
 OR (NOT $7::boolean AND $3 IN ('datacenter','cluster','host','vm','container','storage','backup-server')
 AND EXISTS(SELECT 1 FROM role_assignments a WHERE a.user_id=u.id AND a.scope_kind=$3 AND a.scope_id=$4 AND a.role_id=r.id))))`, actor.OrganizationID, target, g.Kind, g.ID, g.Role, actor.ID, *g.Grant).Scan(&permitted)
		if err != nil {
			return err
		}
		if !permitted {
			return ErrAccountDenied
		}
		if err := requireDelegablePermissions(ctx, tx, actor, target, g.Role); err != nil {
			return err
		}
		action := "auth.scope.revoke"
		sql := "DELETE FROM role_assignments WHERE user_id=$1 AND role_id=$2 AND scope_kind=$3 AND scope_id=$4"
		if *g.Grant {
			action = "auth.scope.grant"
			sql = "INSERT INTO role_assignments(user_id,role_id,scope_kind,scope_id) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING"
		}
		tag, err := tx.Exec(ctx, sql, target, g.Role, g.Kind, g.ID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return accountAudit(ctx, tx, actor, target, action)
	})
}
