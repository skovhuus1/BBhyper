package auth

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-ldap/ldap/v3"
	"github.com/jackc/pgx/v5"
)

type directoryConfig struct {
	Organization string            `json:"organization"`
	Server       string            `json:"server"`
	Mode         string            `json:"mode"`
	BindDN       string            `json:"bindDN"`
	Password     string            `json:"password"`
	CA           string            `json:"ca"`
	Groups       map[string]string `json:"groups"`
	id           string
	tls          *tls.Config
}

type directoryMember struct {
	Identity, DN, Email string
	Roles               []string
}

func (s *Service) ConfigureDirectory(path string) error {
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var cfg directoryConfig
	if json.Unmarshal(data, &cfg) != nil || cfg.Password == "" || cfg.BindDN == "" || cfg.Organization == "" || len(cfg.Groups) == 0 ||
		len(cfg.Groups) > 64 || cfg.Mode != "ldap" && cfg.Mode != "ad" {
		return ErrInput
	}
	u, err := url.Parse(cfg.Server)
	if err != nil || u.Scheme != "ldaps" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return ErrInput
	}
	cfg.tls = &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12}
	if cfg.CA != "" {
		pem, e := os.ReadFile(cfg.CA)
		if e != nil {
			return e
		}
		cfg.tls.RootCAs = x509.NewCertPool()
		if !cfg.tls.RootCAs.AppendCertsFromPEM(pem) {
			return ErrInput
		}
	}
	for dn, role := range cfg.Groups {
		if parsed, e := ldap.ParseDN(dn); e != nil || len(parsed.RDNs) == 0 || role == "" || role == "super-admin" {
			return ErrInput
		}
	}
	cfg.id = fmt.Sprintf("%x", sha256.Sum256([]byte(cfg.Server+"\n"+cfg.Organization+"\n"+cfg.Mode)))
	s.directory = &cfg
	return nil
}
func (c *directoryConfig) connect(ctx context.Context) (*ldap.Conn, error) {
	u, _ := url.Parse(c.Server)
	port := u.Port()
	if port == "" {
		port = "636"
	}
	dial := tls.Dialer{Config: c.tls, NetDialer: &net.Dialer{Timeout: 5 * time.Second}}
	socket, err := dial.DialContext(ctx, "tcp", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		socket.SetDeadline(deadline)
	}
	conn := ldap.NewConn(socket, true)
	conn.SetTimeout(5 * time.Second)
	conn.Start()
	return conn, nil
}
func (c *directoryConfig) read(ctx context.Context) (map[string]*directoryMember, error) {
	conn, err := c.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if err = conn.Bind(c.BindDN, c.Password); err != nil {
		return nil, err
	}
	entry := func(dn, filter string, attrs ...string) (*ldap.Entry, error) {
		result, e := conn.Search(ldap.NewSearchRequest(dn, ldap.ScopeBaseObject, ldap.NeverDerefAliases, 2, 5, false, filter, attrs, nil))
		if e != nil || len(result.Entries) != 1 || len(result.Referrals) > 0 {
			return nil, ErrCredentials
		}
		return result.Entries[0], nil
	}
	members := map[string]*directoryMember{}
	for group, role := range c.Groups {
		g, err := entry(group, "(|(objectClass=groupOfNames)(objectClass=group))", "member")
		if err != nil {
			return nil, err
		}
		for _, attr := range g.Attributes {
			if strings.Contains(strings.ToLower(attr.Name), ";range=") {
				return nil, ErrInput
			}
		}
		for _, dn := range g.GetEqualFoldAttributeValues("member") {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			e, err := entry(dn, "(|(objectClass=person)(objectClass=user))", "mail", "entryUUID", "objectGUID", "userAccountControl", "pwdAccountLockedTime")
			if err != nil {
				return nil, err
			}
			m, err := parseDirectoryMember(e, c.Mode)
			if err != nil {
				return nil, err
			}
			if m == nil {
				continue
			}
			old := members[m.Identity]
			if old == nil {
				old = m
				members[m.Identity] = m
			}
			if old.DN != m.DN || old.Email != m.Email {
				return nil, ErrInput
			}
			if !slices.Contains(old.Roles, role) {
				old.Roles = append(old.Roles, role)
				slices.Sort(old.Roles)
			}
			if len(members) > 5000 {
				return nil, ErrInput
			}
		}
	}
	return members, nil
}
func parseDirectoryMember(entry *ldap.Entry, mode string) (*directoryMember, error) {
	get := entry.GetEqualFoldAttributeValue
	id := strings.ToLower(get("entryUUID"))
	if mode == "ad" {
		code, err := strconv.ParseUint(get("userAccountControl"), 10, 32)
		if err != nil {
			return nil, ErrInput
		}
		if code&2 != 0 {
			return nil, nil
		}
		raw := entry.GetEqualFoldRawAttributeValue("objectGUID")
		if len(raw) != 16 {
			return nil, ErrInput
		}
		id = hex.EncodeToString(raw)
	} else if get("pwdAccountLockedTime") != "" {
		return nil, nil
	}
	email, err := normalizedEmail(get("mail"))
	if err != nil || len(entry.GetEqualFoldAttributeValues("mail")) != 1 || id == "" || entry.DN == "" {
		return nil, ErrInput
	}
	return &directoryMember{Identity: id, DN: entry.DN, Email: email}, nil
}

func (s *Service) RunDirectory(ctx context.Context, log *slog.Logger) {
	if s.directory == nil {
		return
	}
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		round, cancel := context.WithTimeout(ctx, 45*time.Second)
		people, err := s.directory.read(round)
		if err == nil {
			err = s.applyDirectory(round, people)
		}
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Warn("directory refresh failed, denying directory sessions")
			timeout, cancel := context.WithTimeout(ctx, 5*time.Second)
			if e := s.expireDirectory(timeout); e != nil {
				log.Error("directory revocation unavailable, waiting for expiry")
			}
			cancel()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
func (s *Service) expireDirectory(ctx context.Context) error {
	_, err := s.db.Exec(ctx, `WITH expired AS (UPDATE users SET directory_until=now() WHERE directory_id=$1 RETURNING id)
 DELETE FROM sessions WHERE user_id IN(SELECT id FROM expired)`, s.directory.id)
	return err
}
func (s *Service) applyDirectory(ctx context.Context, people map[string]*directoryMember) error {
	cfg := s.directory
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var ready bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM users u JOIN role_assignments a ON a.user_id=u.id WHERE u.organization_id=$1 AND u.directory_id IS NULL AND u.oidc_issuer IS NULL AND u.disabled_at IS NULL AND a.role_id='super-admin' AND a.scope_kind='organization')`, cfg.Organization).Scan(&ready); err != nil {
			return err
		}
		if !ready {
			return ErrInput
		}
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext($1))", cfg.id); err != nil {
			return err
		}
		for _, role := range cfg.Groups {
			if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM roles WHERE id=$1 AND (organization_id IS NULL OR organization_id=$2))", role, cfg.Organization).Scan(&ready); err != nil {
				return err
			}
			if !ready {
				return ErrInput
			}
		}
		var ids []string
		for _, m := range people {
			ids = append(ids, m.Identity)
			var id string
			if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id IN (SELECT id FROM users WHERE directory_id=$1 AND directory_subject=$2 AND (directory_dn<>$3 OR email<>$4 OR directory_until<=now()))`, cfg.id, m.Identity, m.DN, m.Email); err != nil {
				return err
			}
			err := tx.QueryRow(ctx, `INSERT INTO users(organization_id,email,password_hash,directory_id,directory_subject,directory_dn,directory_until)
 VALUES($1,$2,'!directory',$3,$4,$5,now()+interval '2 minutes')
 ON CONFLICT(directory_id,directory_subject) DO UPDATE SET directory_until=EXCLUDED.directory_until,
 email=EXCLUDED.email,directory_dn=EXCLUDED.directory_dn,disabled_at=NULL
 WHERE users.organization_id=EXCLUDED.organization_id RETURNING id::text`, cfg.Organization, m.Email, cfg.id, m.Identity, m.DN).Scan(&id)
			if err != nil {
				return err
			}
			var roles []string
			if err = tx.QueryRow(ctx, `SELECT ARRAY(SELECT role_id FROM role_assignments WHERE user_id=$1 AND scope_kind='organization' ORDER BY role_id)`, id).Scan(&roles); err != nil {
				return err
			}
			if !slices.Equal(roles, m.Roles) {
				if _, err = tx.Exec(ctx, "DELETE FROM sessions WHERE user_id=$1", id); err != nil {
					return err
				}
				if _, err = tx.Exec(ctx, "DELETE FROM role_assignments WHERE user_id=$1 AND scope_kind='organization'", id); err != nil {
					return err
				}
				for _, role := range m.Roles {
					if _, err = tx.Exec(ctx, `INSERT INTO role_assignments(user_id,role_id,scope_kind,scope_id) VALUES($1,$2,'organization',$3)`, id, role, cfg.Organization); err != nil {
						return err
					}
				}
				if _, err = tx.Exec(ctx, `INSERT INTO audit_logs(organization_id,actor_id,subject_id,action,result) VALUES($1,$2,$2,'directory.role','synced')`, cfg.Organization, id); err != nil {
					return err
				}
			}
		}
		if ids == nil {
			ids = []string{}
		}
		_, err := tx.Exec(ctx, `WITH removed AS (
 UPDATE users SET disabled_at=now(),directory_until=now() WHERE directory_id=$1 AND disabled_at IS NULL AND NOT(directory_subject=ANY($2::text[])) RETURNING id,organization_id),
 revoked AS (DELETE FROM sessions WHERE user_id IN (SELECT id FROM removed)),
 assignments AS (DELETE FROM role_assignments WHERE user_id IN (SELECT id FROM removed))
 INSERT INTO audit_logs(organization_id,actor_id,subject_id,action,result)
 SELECT organization_id,id,id,'directory.removed','disabled' FROM removed`, cfg.id, ids)
		return err
	})
}
func (s *Service) directoryID() string {
	if s.directory == nil {
		return ""
	}
	return s.directory.id
}
func (s *Service) directoryLogin(ctx context.Context, dn, subject, password string) bool {
	if s.directory == nil || dn == "" || password == "" {
		return false
	}
	timeout, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	conn, err := s.directory.connect(timeout)
	if err != nil {
		return false
	}
	defer conn.Close()
	if conn.Bind(dn, password) != nil {
		return false
	}
	attr := "entryUUID"
	if s.directory.Mode == "ad" {
		attr = "objectGUID"
	}
	result, err := conn.Search(ldap.NewSearchRequest(dn, ldap.ScopeBaseObject, ldap.NeverDerefAliases, 1, 5, false, "(objectClass=*)", []string{attr}, nil))
	if err != nil || len(result.Entries) != 1 {
		return false
	}
	raw := result.Entries[0].GetEqualFoldRawAttributeValue(attr)
	if attr == "objectGUID" {
		return hex.EncodeToString(raw) == subject
	}
	return strings.EqualFold(string(raw), subject)
}
