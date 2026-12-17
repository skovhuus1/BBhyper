package auth

import (
	"encoding/json"
	"github.com/go-ldap/ldap/v3"
	"github.com/jackc/pgx/v5/pgxpool"
	"os"
	"strings"
	"testing"
)

func TestDirectoryAD(t *testing.T) {
	attrs := map[string][]string{"userAccountControl": {"512"}, "objectGUID": {strings.Repeat("\x01", 16)}, "mail": {"One@example.test"}}
	parse := func() (*directoryMember, error) {
		return parseDirectoryMember(ldap.NewEntry("cn=one,dc=example", attrs), "ad")
	}
	m, e := parse()
	if e != nil || m.Identity != strings.Repeat("01", 16) || m.Email != "one@example.test" {
		t.Fatal(m, e)
	}
	attrs["userAccountControl"] = []string{"514"}
	if m, e = parse(); e != nil || m != nil {
		t.Fatal("disabled user")
	}
	attrs["userAccountControl"] = []string{"512"}
	delete(attrs, "objectGUID")
	if _, e = parse(); e == nil {
		t.Fatal("missing GUID")
	}
}

func TestDirectoryLDAPS(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_DIRECTORY_DB")
	if dsn == "" {
		t.Skip("requires disposable directory and postgres")
	}
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, e := pgxpool.New(ctx, dsn)
	must(e)
	defer db.Close()
	pass := os.Getenv("BBHYPER_TEST_LDAP_PASSWORD")
	hash, e := hashPassword(pass)
	must(e)
	var org, admin string
	ad := os.Getenv("BBHYPER_TEST_AD") == "1"
	prefix, base, mode, server, bind, group := "", "dc=example,dc=test", "ldap", "ldaps://127.0.0.1:1636", "cn=manager,dc=example,dc=test", "cn=operators,dc=example,dc=test"
	if ad {
		prefix, base, mode, server, bind, group = "ad", "cn=Users,dc=example,dc=test", "ad", "ldaps://127.0.0.1:1637", "Administrator@example.test", "cn=bbhoperators,cn=Users,dc=example,dc=test"
	}
	local := prefix + "breakglass@example.test"
	must(db.QueryRow(ctx, "INSERT INTO organizations(name) VALUES('LDAPS') RETURNING id::text").Scan(&org))
	must(db.QueryRow(ctx, "INSERT INTO users(organization_id,email,password_hash) VALUES($1,$3,$2) RETURNING id::text", org, hash, local).Scan(&admin))
	_, e = db.Exec(ctx, "INSERT INTO role_assignments(user_id,role_id,scope_kind,scope_id) VALUES($1,'super-admin','organization',$2)", admin, org)
	must(e)
	s, e := New(db, "", make([]byte, 32), nil)
	must(e)
	email := prefix + "one@example.test"
	cfg := directoryConfig{Organization: org, Mode: mode, CA: os.Getenv("BBHYPER_TEST_LDAP_CA"), Server: server, BindDN: bind, Password: pass, Groups: map[string]string{group: "read-only"}}
	data, e := json.Marshal(cfg)
	must(e)
	path := t.TempDir() + "/config"
	must(os.WriteFile(path, data, 0600))
	must(s.ConfigureDirectory(path))
	refresh := func() {
		t.Helper()
		people, e := s.directory.read(ctx)
		must(e)
		if len(people) != 1 {
			t.Fatal("membership")
		}
		must(s.applyDirectory(ctx, people))
	}
	rejected := func(tok string) {
		t.Helper()
		if _, e := s.CurrentUser(ctx, tok); e != ErrSession {
			t.Fatal("session not revoked", e)
		}
	}
	refresh()
	tok, e := s.Login(ctx, email, pass)
	must(e)
	refresh()
	user, e := s.CurrentUser(ctx, tok)
	must(e)
	if !user.Can("inventory.read") {
		t.Fatal("role missing")
	}
	if s.directoryLogin(ctx, "cn="+prefix+"one,"+base, "other", pass) {
		t.Fatal("identity mismatch")
	}
	s.directory.Groups[group] = "backup-admin"
	refresh()
	rejected(tok)
	tok, e = s.Login(ctx, email, pass)
	must(e)
	conn, e := s.directory.connect(ctx)
	must(e)
	defer conn.Close()
	must(conn.Bind(cfg.BindDN, pass))
	change := ldap.NewModifyRequest(group, nil)
	change.Replace("member", []string{"cn=" + prefix + "two," + base})
	must(conn.Modify(change))
	refresh()
	rejected(tok)
	if _, e = s.Login(ctx, email, pass); e != ErrCredentials {
		t.Fatal("removed user", e)
	}
	tok, e = s.Login(ctx, prefix+"two@example.test", pass)
	must(e)
	s.directory.Server = "ldaps://127.0.0.1:1"
	if _, e = s.directory.read(ctx); e == nil {
		t.Fatal("expected outage")
	}
	must(s.expireDirectory(ctx))
	rejected(tok)
	if _, e = s.Login(ctx, prefix+"two@example.test", pass); e != ErrCredentials {
		t.Fatal("outage", e)
	}
	_, e = s.Login(ctx, local, pass)
	must(e)
	s.directory.Server = cfg.Server
	refresh()
	rejected(tok)
	tok, e = s.Login(ctx, prefix+"two@example.test", pass)
	must(e)
	if ad {
		disable := ldap.NewModifyRequest("cn=adtwo,"+base, nil)
		disable.Replace("userAccountControl", []string{"514"})
		must(conn.Modify(disable))
		people, e := s.directory.read(ctx)
		must(e)
		if len(people) != 0 {
			t.Fatal("disabled domain account imported")
		}
		must(s.applyDirectory(ctx, people))
		rejected(tok)
		t.Log("verified Samba AD disabled user")
	}
	t.Log("verified LDAPS membership, changed role, removal, outage, local access and recovery")
}
