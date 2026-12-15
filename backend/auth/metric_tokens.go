package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

const (
	MetricsExportPermission = "metrics.export"
	metricTokenPrefix       = "bbhmt_"
)

var (
	ErrMetricToken        = errors.New("invalid or expired metrics token")
	ErrMetricTokenInput   = errors.New("invalid metrics token name or lifetime")
	ErrMetricTokenMissing = errors.New("metrics token not found")
)

type MetricToken struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	CreatedAt time.Time  `json:"createdAt"`
	ExpiresAt time.Time  `json:"expiresAt"`
	RevokedAt *time.Time `json:"revokedAt"`
}

func (s *Service) ListMetricTokens(ctx context.Context, organizationID string) ([]MetricToken, error) {
	rows, err := s.db.Query(ctx, `SELECT id::text,name,created_at,expires_at,revoked_at FROM api_tokens
		WHERE organization_id=$1 AND permission_id=$2 ORDER BY created_at DESC,id`, organizationID, MetricsExportPermission)
	if err != nil {
		return nil, err
	}
	tokens, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (MetricToken, error) {
		var token MetricToken
		err := row.Scan(&token.ID, &token.Name, &token.CreatedAt, &token.ExpiresAt, &token.RevokedAt)
		return token, err
	})
	if tokens == nil && err == nil {
		tokens = []MetricToken{}
	}
	return tokens, err
}

func (s *Service) CreateMetricToken(ctx context.Context, actor User, name string, days int) (MetricToken, string, error) {
	name, secret, digest, issueErr := issueToken(metricTokenPrefix, name, days)
	if issueErr != nil {
		return MetricToken{}, "", issueErr
	}
	var metadata MetricToken
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `INSERT INTO api_tokens (organization_id,created_by,permission_id,name,token_digest,expires_at)
			VALUES ($1,$2,$3,$4,$5,statement_timestamp()+make_interval(days=>$6))
			RETURNING id::text,name,created_at,expires_at`,
			actor.OrganizationID, actor.ID, MetricsExportPermission, name, digest[:], days).
			Scan(&metadata.ID, &metadata.Name, &metadata.CreatedAt, &metadata.ExpiresAt)
		if err != nil {
			return err
		}
		return auditToken(ctx, tx, actor, metadata.ID, "auth.metrics_token.create")
	})
	if err != nil {
		return MetricToken{}, "", err
	}
	return metadata, secret, nil
}

func (s *Service) RevokeMetricToken(ctx context.Context, actor User, id string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		result, err := tx.Exec(ctx, `UPDATE api_tokens SET revoked_at=statement_timestamp()
			WHERE id=$1 AND organization_id=$2 AND permission_id=$3 AND revoked_at IS NULL`,
			id, actor.OrganizationID, MetricsExportPermission)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			var exists bool
			err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM api_tokens
				WHERE id=$1 AND organization_id=$2 AND permission_id=$3)`, id, actor.OrganizationID, MetricsExportPermission).Scan(&exists)
			if err == nil && !exists {
				return ErrMetricTokenMissing
			}
			return err
		}
		return auditToken(ctx, tx, actor, id, "auth.metrics_token.revoke")
	})
}

func (s *Service) MetricScrapeOrganization(ctx context.Context, secret string) (string, error) {
	encoded, ok := strings.CutPrefix(secret, metricTokenPrefix)
	if !ok || len(encoded) != base64.RawURLEncoding.EncodedLen(32) {
		return "", ErrMetricToken
	}
	var raw [32]byte
	if size, err := base64.RawURLEncoding.Strict().Decode(raw[:], []byte(encoded)); err != nil || size != len(raw) {
		clear(raw[:])
		return "", ErrMetricToken
	}
	clear(raw[:])
	digest := sha256.Sum256([]byte(secret))
	var organizationID string
	err := s.db.QueryRow(ctx, `SELECT organization_id::text FROM api_tokens
		WHERE token_digest=$1 AND permission_id=$2 AND revoked_at IS NULL AND expires_at>statement_timestamp()`,
		digest[:], MetricsExportPermission).Scan(&organizationID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrMetricToken
	}
	return organizationID, err
}

func auditToken(ctx context.Context, tx pgx.Tx, actor User, id, action string) error {
	_, err := tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
		VALUES ($1,$2,$3,$4,'success')`, actor.OrganizationID, actor.ID, id, action)
	return err
}

func issueToken(prefix, name string, days int) (string, string, [32]byte, error) {
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 100 ||
		strings.IndexFunc(name, unicode.IsControl) >= 0 || days < 1 || days > 365 {
		return "", "", [32]byte{}, ErrMetricTokenInput
	}
	var entropy [32]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return "", "", [32]byte{}, err
	}
	secret := prefix + base64.RawURLEncoding.EncodeToString(entropy[:])
	clear(entropy[:])
	digest := sha256.Sum256([]byte(secret))
	return name, secret, digest, nil
}
