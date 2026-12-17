package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrCredentials   = errors.New("invalid credentials")
	ErrSetupComplete = errors.New("the first administrator already exists")
	ErrInput         = errors.New("invalid account input")
	ErrSession       = errors.New("invalid or expired session")
)

const SessionLifetime = 12 * time.Hour

type User struct {
	ID             string   `json:"id"`
	OrganizationID string   `json:"organizationId"`
	Email          string   `json:"email"`
	Username       string   `json:"username,omitempty"`
	Permissions    []string `json:"permissions"`
}

func (u User) Can(permission string) bool {
	for _, granted := range u.Permissions {
		if granted == permission {
			return true
		}
	}
	return false
}

type Service struct {
	directory         *directoryConfig
	db                *pgxpool.Pool
	bootstrapDigest   [32]byte
	bootstrapEnabled  bool
	csrfKey           [32]byte
	missingUserDigest string
	installerAccount  *InstallerAccount
}

func New(db *pgxpool.Pool, bootstrapToken string, masterKey []byte, installerAccount *InstallerAccount) (*Service, error) {
	dummyHash, err := hashPassword("internal-placeholder-account")
	if err != nil {
		return nil, err
	}
	mac := hmac.New(sha256.New, masterKey)
	mac.Write([]byte("virtualization-platform/session-csrf/v1"))
	service := &Service{
		db:                db,
		bootstrapDigest:   sha256.Sum256([]byte(bootstrapToken)),
		bootstrapEnabled:  len(bootstrapToken) >= 32,
		missingUserDigest: dummyHash,
		installerAccount:  installerAccount,
	}
	copy(service.csrfKey[:], mac.Sum(nil))
	return service, nil
}

func (s *Service) UsesInstallerAccount() bool { return s.installerAccount != nil }

func (s *Service) SetupRequired(ctx context.Context) (bool, error) {
	var required bool
	err := s.db.QueryRow(ctx, "SELECT NOT EXISTS(SELECT 1 FROM users)").Scan(&required)
	return required, err
}

func (s *Service) Bootstrap(ctx context.Context, identifier, password, token string,
	initialize func(context.Context, pgx.Tx, User) error) (string, error) {
	tokenDigest := sha256.Sum256([]byte(token))
	if !s.bootstrapEnabled || subtle.ConstantTimeCompare(tokenDigest[:], s.bootstrapDigest[:]) != 1 {
		return "", ErrCredentials
	}
	email, username, err := loginIdentity(identifier)
	if err != nil {
		return "", err
	}
	var hash string
	if account := s.installerAccount; account != nil {
		valid := verifyPassword(password, account.PasswordHash)
		if username != account.Username || !valid {
			return "", ErrCredentials
		}
		hash = account.PasswordHash
	} else {
		hash, err = hashPassword(password)
		if err != nil {
			return "", fmt.Errorf("%w: %w", ErrInput, err)
		}
	}

	var sessionToken string
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var singleton bool
		if err := tx.QueryRow(ctx, "SELECT singleton FROM installation FOR UPDATE").Scan(&singleton); err != nil {
			return err
		}
		var initialized bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM users)").Scan(&initialized); err != nil {
			return err
		}
		if initialized {
			return ErrSetupComplete
		}
		var orgID, userID string
		if err := tx.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ($1) RETURNING id::text",
			"BBHyper").Scan(&orgID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO users (organization_id, email, username, password_hash)
			VALUES ($1, NULLIF($2, ''), NULLIF($3, ''), $4) RETURNING id::text`, orgID, email, username, hash).Scan(&userID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO role_assignments (user_id, role_id, scope_kind, scope_id)
			VALUES ($1, 'super-admin', 'organization', $2)`, userID, orgID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO audit_logs (organization_id, actor_id, action, result)
			VALUES ($1, $2, 'auth.bootstrap', 'success')`, orgID, userID); err != nil {
			return err
		}
		if initialize != nil {
			if err := initialize(ctx, tx, User{ID: userID, OrganizationID: orgID, Email: email, Username: username}); err != nil {
				return err
			}
		}
		sessionToken, err = issueSession(ctx, tx, userID)
		return err
	})
	return sessionToken, err
}

func loginIdentity(identifier string) (email, username string, err error) {
	identifier = strings.ToLower(strings.TrimSpace(identifier))
	if usernamePattern.MatchString(identifier) {
		return "", identifier, nil
	}
	email, err = normalizedEmail(identifier)
	return email, "", err
}

func (s *Service) Login(ctx context.Context, identifier, password string) (string, error) {
	email, username, err := loginIdentity(identifier)
	if err != nil || len(password) > 512 {
		return "", ErrCredentials
	}
	var userID, orgID, hash, dn, subject string
	err = s.db.QueryRow(ctx, `SELECT id::text, organization_id::text, password_hash,COALESCE(directory_dn,''),COALESCE(directory_subject,'')
		FROM users WHERE (email = NULLIF($1, '') OR username = NULLIF($2, ''))
		AND disabled_at IS NULL AND oidc_issuer IS NULL AND (directory_id IS NULL OR (directory_id=$3 AND directory_until>now()))`, email, username, s.directoryID()).Scan(&userID, &orgID, &hash, &dn, &subject)
	if errors.Is(err, pgx.ErrNoRows) {
		verifyPassword(password, s.missingUserDigest)
		return "", ErrCredentials
	}
	if err != nil {
		return "", err
	}
	if (dn == "" && !verifyPassword(password, hash)) || (dn != "" && !s.directoryLogin(ctx, dn, subject, password)) {
		return "", ErrCredentials
	}
	var token string
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var activeUser string
		if err := tx.QueryRow(ctx, `SELECT id::text FROM users
			WHERE id = $1 AND disabled_at IS NULL AND password_hash = $2 AND oidc_issuer IS NULL AND (directory_id IS NULL OR (directory_id=$3 AND directory_dn=$4 AND directory_subject=$5 AND directory_until>now())) FOR SHARE`,
			userID, hash, s.directoryID(), dn, subject).Scan(&activeUser); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrCredentials
			}
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO audit_logs (organization_id, actor_id, action, result)
			VALUES ($1, $2, 'auth.login', 'success')`, orgID, userID); err != nil {
			return err
		}
		token, err = issueSession(ctx, tx, userID)
		return err
	})
	return token, err
}

func (s *Service) CurrentUser(ctx context.Context, token string) (User, error) {
	digest, err := digestSession(token)
	if err != nil {
		return User{}, err
	}
	var user User
	err = s.db.QueryRow(ctx, `SELECT u.id::text, u.organization_id::text, COALESCE(u.email, ''), COALESCE(u.username, ''),
		ARRAY(SELECT DISTINCT rp.permission_id
			FROM role_assignments ra JOIN role_permissions rp ON rp.role_id = ra.role_id
			WHERE ra.user_id = u.id AND ra.scope_kind = 'organization' AND ra.scope_id = u.organization_id
			ORDER BY rp.permission_id)
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_digest = $1 AND s.expires_at > now() AND u.disabled_at IS NULL AND (u.directory_id IS NULL OR (u.directory_id=$2 AND u.directory_until>now()))`,
		digest[:], s.directoryID()).Scan(&user.ID, &user.OrganizationID, &user.Email, &user.Username, &user.Permissions)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrSession
	}
	return user, err
}

func (s *Service) Logout(ctx context.Context, user User, token string) error {
	digest, err := digestSession(token)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM sessions WHERE token_digest = $1 AND user_id = $2",
			digest[:], user.ID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO audit_logs (organization_id, actor_id, action, result)
			VALUES ($1, $2, 'auth.logout', 'success')`, user.OrganizationID, user.ID)
		return err
	})
}

func (s *Service) CSRFToken(sessionToken string) string {
	mac := hmac.New(sha256.New, s.csrfKey[:])
	mac.Write([]byte(sessionToken))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Service) VerifyCSRF(sessionToken, csrfToken string) bool {
	return hmac.Equal([]byte(s.CSRFToken(sessionToken)), []byte(csrfToken))
}

func issueSession(ctx context.Context, tx pgx.Tx, userID string) (string, error) {
	return issueSessionUntil(ctx, tx, userID, time.Now().Add(SessionLifetime))
}

func issueSessionUntil(ctx context.Context, tx pgx.Tx, userID string, until time.Time) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	if _, err := tx.Exec(ctx, "INSERT INTO sessions (token_digest, user_id, expires_at) VALUES ($1, $2, $3)",
		digest[:], userID, until); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func digestSession(token string) ([32]byte, error) {
	if len(token) != base64.RawURLEncoding.EncodedLen(32) {
		return [32]byte{}, ErrSession
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) != 32 {
		return [32]byte{}, ErrSession
	}
	return sha256.Sum256(raw), nil
}

func normalizedEmail(value string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(value))
	parsed, err := mail.ParseAddress(email)
	if err != nil || parsed.Name != "" || parsed.Address != email || len(email) > 254 {
		return "", fmt.Errorf("%w: enter a valid email address", ErrInput)
	}
	return email, nil
}

func (s *Service) FederatedSession(ctx context.Context, issuer, subject, factor string, until time.Time) (string, error) {
	if issuer == "" || subject == "" || (factor != "totp" && factor != "webauthn") || !time.Now().Before(until) {
		return "", ErrCredentials
	}
	var token string
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var id, org string
		if err := tx.QueryRow(ctx, `SELECT id::text,organization_id::text FROM users WHERE oidc_issuer=$1 AND oidc_subject=$2 AND disabled_at IS NULL FOR SHARE`, issuer, subject).Scan(&id, &org); err != nil {
			return ErrCredentials
		}
		if _, err := tx.Exec(ctx, `INSERT INTO audit_logs(organization_id,actor_id,action,result) VALUES($1,$2,'auth.login','success'),($1,$2,'auth.oidc',$3)`, org, id, factor); err != nil {
			return err
		}
		var err error
		token, err = issueSessionUntil(ctx, tx, id, until)
		return err
	})
	return token, err
}
