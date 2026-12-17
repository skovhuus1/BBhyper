package auth

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

const ReadUsersPermission = "users.read"
const ManageUsersPermission = "users.manage"
const AccountPageSize = 25

var (
	ErrAccountNotFound = errors.New("account not found")
	ErrAccountConflict = errors.New("username already registered")
	ErrAccountSelf     = errors.New("cannot change the acting administrator from the directory")
	ErrAccountDenied   = errors.New("cannot administer local accounts")
)

type DirectoryAccount struct {
	Directory bool       `json:"directory,omitempty"`
	ID        string     `json:"id"`
	Username  string     `json:"username,omitempty"`
	Email     string     `json:"email,omitempty"`
	Roles     []string   `json:"roles"`
	Active    bool       `json:"active"`
	LastLogin *time.Time `json:"lastLogin,omitempty"`
}

type DirectoryRole struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Permissions []string `json:"permissions"`
	Custom      bool     `json:"custom,omitempty"`
	Revision    int      `json:"revision,omitempty"`
}

type AccountDirectory struct {
	Accounts              []DirectoryAccount `json:"accounts"`
	Roles                 []DirectoryRole    `json:"roles"`
	AssignablePermissions []string           `json:"assignablePermissions,omitempty"`
	Total                 int                `json:"total"`
}

type CreateAccountInput struct {
	Username string `json:"username"`
	Password string `json:"password"`
	RoleID   string `json:"roleId"`
}

type ChangeAccountInput struct {
	Active *bool  `json:"active,omitempty"`
	RoleID string `json:"roleId,omitempty"`
}

// LocalAccounts reports only the organization scope used for management authorization.
func (s *Service) LocalAccounts(ctx context.Context, organization, filter string, offset int) (AccountDirectory, error) {
	out := AccountDirectory{Accounts: []DirectoryAccount{}, Roles: []DirectoryRole{}}
	if len(filter) > 160 || offset < 0 || offset > 1000000 {
		return out, ErrInput
	}

	const matchingAccount = `u.organization_id=$1 AND
		($2='' OR strpos(lower(COALESCE(u.username,'')), $2)>0 OR strpos(lower(COALESCE(u.email,'')), $2)>0)`
	filter = strings.ToLower(strings.TrimSpace(filter))
	err := pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM users u WHERE "+matchingAccount, organization, filter).Scan(&out.Total); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT u.id::text, COALESCE(u.username,''), COALESCE(u.email,''),
			ARRAY(SELECT ra.role_id FROM role_assignments ra WHERE ra.user_id=u.id AND ra.scope_kind='organization'
				AND ra.scope_id=u.organization_id ORDER BY ra.role_id),
			u.directory_id IS NOT NULL,u.disabled_at IS NULL AND (u.directory_id IS NULL OR u.directory_until>now()),
			(SELECT occurred_at FROM audit_logs a WHERE a.organization_id=u.organization_id AND a.actor_id=u.id
				AND a.action='auth.login' AND a.result='success' ORDER BY a.occurred_at DESC LIMIT 1)
			FROM users u WHERE `+matchingAccount+
			" ORDER BY COALESCE(u.username,u.email),u.id LIMIT $3 OFFSET $4", organization, filter, AccountPageSize, offset)
		if err != nil {
			return err
		}
		out.Accounts, err = pgx.AppendRows(out.Accounts, rows, func(row pgx.CollectableRow) (DirectoryAccount, error) {
			var account DirectoryAccount
			err := row.Scan(&account.ID, &account.Username, &account.Email, &account.Roles, &account.Directory, &account.Active, &account.LastLogin)
			return account, err
		})
		if err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT r.id,r.name,ARRAY(SELECT rp.permission_id
			FROM role_permissions rp WHERE rp.role_id=r.id ORDER BY rp.permission_id),
			r.organization_id IS NOT NULL,r.revision FROM roles r
			WHERE r.organization_id IS NULL OR r.organization_id=$1 ORDER BY lower(r.name),r.id`, organization)
		if err != nil {
			return err
		}
		out.Roles, err = pgx.AppendRows(out.Roles, rows, func(row pgx.CollectableRow) (DirectoryRole, error) {
			var role DirectoryRole
			err := row.Scan(&role.ID, &role.Name, &role.Permissions, &role.Custom, &role.Revision)
			return role, err
		})
		if err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT ARRAY(SELECT id FROM permissions WHERE id<>$1 ORDER BY id)`, ManageRolesPermission).
			Scan(&out.AssignablePermissions)
	})
	return out, err
}

func (s *Service) CreateLocalAccount(ctx context.Context, actor User, input CreateAccountInput) (string, error) {
	username := strings.ToLower(strings.TrimSpace(input.Username))
	if !usernamePattern.MatchString(username) || len(input.RoleID) == 0 || len(input.RoleID) > 80 {
		return "", ErrInput
	}
	hash, err := hashPassword(input.Password)
	if err != nil {
		return "", ErrInput
	}
	var id string
	err = s.withAdministration(ctx, actor, ManageUsersPermission, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO users (organization_id,username,password_hash)
			VALUES ($1,$2,$3) RETURNING id::text`, actor.OrganizationID, username, hash).Scan(&id); err != nil {
			var pg *pgconn.PgError
			if errors.As(err, &pg) && pg.Code == "23505" {
				return ErrAccountConflict
			}
			return err
		}
		if err := replaceOrganizationRole(ctx, tx, actor, id, input.RoleID); err != nil {
			return err
		}
		return accountAudit(ctx, tx, actor, id, "auth.user.create")
	})
	return id, err
}

func (s *Service) ChangeLocalAccount(ctx context.Context, actor User, target string, input ChangeAccountInput) error {
	var uuid pgtype.UUID
	if err := uuid.Scan(target); err != nil || !uuid.Valid || (input.Active == nil) == (input.RoleID == "") || len(input.RoleID) > 80 {
		return ErrInput
	}
	if strings.EqualFold(actor.ID, target) {
		return ErrAccountSelf
	}

	return s.withAdministration(ctx, actor, ManageUsersPermission, func(tx pgx.Tx) error {
		var accountID string
		err := tx.QueryRow(ctx, `SELECT id::text FROM users
			WHERE id=$1 AND organization_id=$2 AND directory_id IS NULL FOR UPDATE`, uuid, actor.OrganizationID).Scan(&accountID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrAccountNotFound
		}
		if err != nil {
			return err
		}
		if input.RoleID != "" {
			if err := replaceOrganizationRole(ctx, tx, actor, accountID, input.RoleID); err != nil {
				return err
			}
			return accountAudit(ctx, tx, actor, accountID, "auth.user.role")
		}
		if err := requireDelegablePermissions(ctx, tx, actor, accountID, ""); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET disabled_at=CASE WHEN $2 THEN NULL
			ELSE COALESCE(disabled_at,now()) END WHERE id=$1`, accountID, *input.Active); err != nil {
			return err
		}
		action := "auth.user.enable"
		if !*input.Active {
			if _, err := tx.Exec(ctx, "DELETE FROM sessions WHERE user_id=$1", accountID); err != nil {
				return err
			}
			action = "auth.user.disable"
		}
		return accountAudit(ctx, tx, actor, accountID, action)
	})
}

func (s *Service) withAdministration(ctx context.Context, actor User, permission string, mutate func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// Serialize changes in each organization before rechecking the acting account.
		var org string
		if err := tx.QueryRow(ctx, "SELECT id::text FROM organizations WHERE id=$1 FOR UPDATE", actor.OrganizationID).Scan(&org); err != nil {
			return err
		}
		var allowed bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users u JOIN role_assignments ra ON ra.user_id=u.id
			JOIN role_permissions rp ON rp.role_id=ra.role_id
			WHERE u.id=$1 AND u.organization_id=$2 AND u.disabled_at IS NULL
			AND ra.scope_kind='organization' AND ra.scope_id=$2 AND rp.permission_id=$3)`, actor.ID, org, permission).Scan(&allowed); err != nil {
			return err
		}
		if !allowed {
			return ErrAccountDenied
		}
		return mutate(tx)
	})
}

func requireDelegablePermissions(ctx context.Context, tx pgx.Tx, actor User, target, role string) error {
	var allowed bool
	err := tx.QueryRow(ctx, `SELECT NOT EXISTS (
		SELECT rp.permission_id FROM role_permissions rp WHERE rp.role_id=$4 OR rp.role_id IN (
			SELECT ra.role_id FROM role_assignments ra WHERE ra.user_id=$3::uuid
			AND ra.scope_kind='organization' AND ra.scope_id=$2
		)
		EXCEPT
		SELECT rp.permission_id FROM role_assignments ra JOIN role_permissions rp ON rp.role_id=ra.role_id
		WHERE ra.user_id=$1 AND ra.scope_kind='organization' AND ra.scope_id=$2
	)`, actor.ID, actor.OrganizationID, target, role).Scan(&allowed)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrAccountDenied
	}
	return nil
}

func replaceOrganizationRole(ctx context.Context, tx pgx.Tx, actor User, id, role string) error {
	org := actor.OrganizationID
	var valid bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM roles WHERE id=$1 AND (organization_id IS NULL OR organization_id=$2))",
		role, org).Scan(&valid); err != nil {
		return err
	}
	if !valid {
		return ErrInput
	}
	if err := requireDelegablePermissions(ctx, tx, actor, id, role); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM role_assignments
		WHERE user_id=$1 AND scope_kind='organization' AND scope_id=$2 AND role_id<>$3`, id, org, role); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO role_assignments (user_id,role_id,scope_kind,scope_id)
		VALUES ($1,$2,'organization',$3) ON CONFLICT DO NOTHING`, id, role, org)
	return err
}

func accountAudit(ctx context.Context, tx pgx.Tx, actor User, subject, action string) error {
	_, err := tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
		VALUES ($1,$2,$3,$4,'success')`, actor.OrganizationID, actor.ID, subject, action)
	return err
}
