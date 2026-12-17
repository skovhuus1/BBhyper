package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

const ManageAPITokens = "api.tokens.manage"
const apiTokenPrefix = "bbhat_"

var readScopes = []string{"inventory.read", "tasks.read", "metrics.read", "features.read", "audit.read"}
var ErrTokenScope = errors.New("API token scope unavailable")

type APIToken struct {
	MetricToken
	Scope   string `json:"scope"`
	Owner   string `json:"ownerId"`
	Enabled bool   `json:"enabled"`
}

// Require both grants on every use. The digest never grants permissions
// beyond those currently held by its creator in the issuing organization.
const validTokenOwner = `EXISTS (SELECT 1 FROM users u
 JOIN role_assignments ra ON ra.user_id=u.id AND ra.scope_kind='organization' AND ra.scope_id=u.organization_id
 JOIN role_permissions rp ON rp.role_id=ra.role_id
 WHERE u.id=t.created_by AND u.directory_id IS NULL AND u.oidc_issuer IS NULL AND u.organization_id=t.organization_id AND u.disabled_at IS NULL
 AND rp.permission_id IN ('api.tokens.manage',t.permission_id)
 GROUP BY u.id HAVING count(DISTINCT rp.permission_id)=2)`

func AvailableTokenScopes(user User) []string {
	scopes := []string{}
	for _, scope := range readScopes {
		if user.Can(scope) && user.Can(ManageAPITokens) {
			scopes = append(scopes, scope)
		}
	}
	return scopes
}

func (s *Service) ListAPITokens(ctx context.Context, user User) ([]APIToken, error) {
	if !user.Can(ManageAPITokens) {
		return nil, ErrTokenScope
	}
	rows, err := s.db.Query(ctx, `SELECT t.id::text,t.name,t.created_at,t.expires_at,t.revoked_at,t.permission_id,t.created_by::text,
 t.revoked_at IS NULL AND t.expires_at>statement_timestamp() AND `+validTokenOwner+`
 FROM api_tokens t WHERE t.organization_id=$1 AND t.permission_id=ANY($2::text[]) ORDER BY t.created_at DESC,t.id`, user.OrganizationID, readScopes)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows([]APIToken{}, rows, func(row pgx.CollectableRow) (APIToken, error) {
		var item APIToken
		err := row.Scan(&item.ID, &item.Name, &item.CreatedAt, &item.ExpiresAt, &item.RevokedAt, &item.Scope, &item.Owner, &item.Enabled)
		return item, err
	})
}

func (s *Service) CreateAPIToken(ctx context.Context, user User, name, scope string, days int) (APIToken, string, error) {
	if !slices.Contains(AvailableTokenScopes(user), scope) {
		return APIToken{}, "", ErrTokenScope
	}
	name, secret, digest, issueErr := issueToken(apiTokenPrefix, name, days)
	if issueErr != nil {
		return APIToken{}, "", issueErr
	}
	item := APIToken{Scope: scope, Owner: user.ID, Enabled: true}
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var local bool
		if err := tx.QueryRow(ctx, "SELECT directory_id IS NULL AND oidc_issuer IS NULL FROM users WHERE id=$1", user.ID).Scan(&local); err != nil {
			return err
		}
		if !local {
			return ErrInput
		}
		err := tx.QueryRow(ctx, `INSERT INTO api_tokens (organization_id,created_by,permission_id,name,token_digest,expires_at)
 SELECT t.organization_id,t.created_by,t.permission_id,$4,$5,statement_timestamp()+$6::integer*interval '1 day'
 FROM (SELECT $1::uuid AS organization_id,$2::uuid AS created_by,$3::text AS permission_id) t WHERE `+validTokenOwner+`
 RETURNING id::text,name,created_at,expires_at`, user.OrganizationID, user.ID, scope, name, digest[:], days).Scan(&item.ID, &item.Name, &item.CreatedAt, &item.ExpiresAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTokenScope
		}
		if err != nil {
			return err
		}
		return auditToken(ctx, tx, user, item.ID, "auth.api_token.create")
	})
	if err != nil {
		return APIToken{}, "", err
	}
	return item, secret, nil
}

func (s *Service) RevokeAPIToken(ctx context.Context, user User, id string) error {
	if !user.Can(ManageAPITokens) {
		return ErrTokenScope
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var revoked bool
		err := tx.QueryRow(ctx, `SELECT revoked_at IS NOT NULL FROM api_tokens WHERE id=$1 AND organization_id=$2 AND permission_id=ANY($3::text[]) FOR UPDATE`, id, user.OrganizationID, readScopes).Scan(&revoked)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMetricTokenMissing
		}
		if err != nil || revoked {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE api_tokens SET revoked_at=statement_timestamp() WHERE id=$1`, id); err != nil {
			return err
		}
		return auditToken(ctx, tx, user, id, "auth.api_token.revoke")
	})
}

func (s *Service) APITokenUser(ctx context.Context, secret string) (User, error) {
	encoded, ok := strings.CutPrefix(secret, apiTokenPrefix)
	if !ok || len(encoded) != base64.RawURLEncoding.EncodedLen(32) {
		return User{}, ErrSession
	}
	var raw [32]byte
	n, err := base64.RawURLEncoding.Strict().Decode(raw[:], []byte(encoded))
	clear(raw[:])
	if err != nil || n != 32 {
		return User{}, ErrSession
	}
	digest := sha256.Sum256([]byte(secret))
	var user User
	var scope string
	err = s.db.QueryRow(ctx, `SELECT t.created_by::text,t.organization_id::text,t.permission_id FROM api_tokens t
 WHERE t.token_digest=$1 AND t.permission_id=ANY($2::text[]) AND t.revoked_at IS NULL
 AND t.expires_at>statement_timestamp() AND `+validTokenOwner, digest[:], readScopes).Scan(&user.ID, &user.OrganizationID, &scope)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrSession
	}
	if err != nil {
		return User{}, err
	}
	user.Permissions = []string{scope}
	return user, nil
}
