package api

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/oauth2"
	"virtualization-platform/backend/auth"
)

func TestFederatedAccess(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_DIRECTORY_DB")
	if dsn == "" {
		t.Skip("requires disposable postgres and redis")
	}
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	ctx := t.Context()
	db, e := pgxpool.New(ctx, dsn)
	must(e)
	defer db.Close()
	cache := redis.NewClient(&redis.Options{Addr: os.Getenv("BBHYPER_TEST_RECOVERY_REDIS")})
	defer cache.Close()
	service, e := auth.New(db, "", make([]byte, 32), nil)
	must(e)
	s := &Server{auth: service, secure: true, origin: "https://bbh.test", redis: cache, db: db}
	key, e := rsa.GenerateKey(rand.Reader, 2048)
	must(e)
	signer, e := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, (&jose.SignerOptions{}).WithHeader("kid", "fixture"))
	must(e)
	var confirmed sync.Map
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/keys" {
			json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "fixture", Use: "sig", Algorithm: "RS256"}}})
			return
		}
		code, e := url.ParseQuery(r.FormValue("code"))
		if e != nil || r.URL.Path != "/token" || oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) != code.Get("code_challenge") || code.Get("code_challenge_method") != "S256" {
			w.WriteHeader(400)
			return
		}
		actual, ok := confirmed.LoadAndDelete(code.Get("nonce"))
		if !ok || actual != code.Get("acr_values") {
			w.WriteHeader(403)
			return
		}
		now := time.Now()
		claims := map[string]any{"iss": "https://" + r.Host, "sub": "external", "aud": "panel", "iat": now.Unix(), "auth_time": now.Unix(), "exp": now.Add(time.Minute).Unix(), "nonce": code.Get("nonce"), "acr": code.Get("acr_values")}
		signed, e := jwt.Signed(signer).Claims(claims).Serialize()
		if e != nil {
			t.Error(e)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"access_token": "fixture", "token_type": "Bearer", "id_token": signed})
	}))
	defer provider.Close()
	b, e := json.Marshal(federation{Issuer: provider.URL, Authorization: provider.URL + "/authorize", Token: provider.URL + "/token", JWKS: provider.URL + "/keys", ClientID: "panel", ClientSecret: rand.Text(), TOTP: "require-totp", WebAuthn: "require-webauthn"})
	must(e)
	path := t.TempDir() + "/oidc"
	must(os.WriteFile(path, b, 0600))
	must(s.ConfigureOIDC(path))
	s.federated.client.Transport = provider.Client().Transport
	var user string
	must(db.QueryRow(ctx, `WITH org AS (INSERT INTO organizations(name) VALUES('OIDC') RETURNING id)
 INSERT INTO users(organization_id,email,password_hash,oidc_issuer,oidc_subject)
 SELECT id,'federated@example.test','!oidc',$1,'external' FROM org RETURNING id::text`, provider.URL).Scan(&user))
	if _, e := service.Login(ctx, "federated@example.test", "!oidc"); e != auth.ErrCredentials {
		t.Fatal("password fallback", e)
	}
	for _, mode := range []string{"totp", "webauthn", "lost", "downgrade", "nonce", "expired", "unlinked"} {
		factor := "totp"
		if mode == "webauthn" {
			factor = mode
		}
		rec := httptest.NewRecorder()
		s.startFederation(rec, httptest.NewRequest("GET", "/api/v1/oidc/start?factor="+factor, nil))
		if rec.Code != 303 {
			t.Fatal(rec.Code)
		}
		location, e := rec.Result().Location()
		must(e)
		binding := rec.Result().Cookies()[0]
		params := location.Query()
		if params.Get("acr_values") != "require-"+factor {
			t.Fatal("factor")
		}
		if mode == "totp" || mode == "webauthn" {
			testFactor(t, factor, params.Get("nonce"))
		}
		if mode == "downgrade" {
			params.Set("acr_values", "password")
		}
		if mode == "nonce" {
			params.Set("nonce", "different")
		}
		if mode != "lost" {
			confirmed.Store(params.Get("nonce"), params.Get("acr_values"))
		}
		query := url.Values{"state": {params.Get("state")}, "code": {params.Encode()}}
		if mode == "lost" {
			query.Del("code")
			query.Set("error", "access_denied")
		}
		callback := func(cookie *http.Cookie) *http.Response {
			req := httptest.NewRequest("GET", "/api/v1/oidc/callback?"+query.Encode(), nil)
			req.AddCookie(cookie)
			rec := httptest.NewRecorder()
			s.finishFederation(rec, req)
			return rec.Result()
		}
		denied := func(res *http.Response) {
			t.Helper()
			if res.Header.Get("Location") != "/?oidc=failed" {
				t.Fatal(mode, "unexpected access")
			}
		}
		denied(callback(challengeBinding("unrelated", 300)))
		res := callback(binding)
		denied(callback(binding))
		if mode == "lost" || mode == "downgrade" || mode == "nonce" {
			denied(res)
			continue
		}
		if res.Header.Get("Location") != "/" {
			t.Fatal(mode, "unexpected denial")
		}
		var token string
		for _, c := range res.Cookies() {
			if c.Name == s.cookieName() {
				token = c.Value
				if c.MaxAge < 1 || c.MaxAge > 60 {
					t.Fatal("expiry")
				}
			}
		}
		u, e := service.CurrentUser(ctx, token)
		if e != nil || u.ID != user {
			t.Fatal("identity", e)
		}
		if mode == "expired" {
			_, e = db.Exec(ctx, "UPDATE sessions SET expires_at=now() WHERE user_id=$1", user)
			must(e)
		} else if mode == "unlinked" {
			_, e = db.Exec(ctx, "UPDATE users SET oidc_subject='new' WHERE id=$1", user)
			must(e)
		} else {
			continue
		}
		if _, e = service.CurrentUser(ctx, token); e != auth.ErrSession {
			t.Fatal("session survived", e)
		}
	}
}
