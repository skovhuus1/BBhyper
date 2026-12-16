package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
	"virtualization-platform/backend/auth"
)

const challengeCookie = "__Host-bbh-oidc"

type federation struct {
	Issuer, ClientID, ClientSecret, Authorization, Token, JWKS, TOTP, WebAuthn string
	client                                                                     *http.Client
	oauth                                                                      oauth2.Config
	verify                                                                     *oidc.IDTokenVerifier
}
type loginChallenge struct {
	Nonce, Verifier, Factor string
	Created                 int64
}

func (s *Server) ConfigureOIDC(path string) error {
	if path == "" {
		return nil
	}
	b, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	var f federation
	if json.Unmarshal(b, &f) != nil || !s.secure || f.ClientID == "" || f.ClientSecret == "" || f.TOTP == "" || f.WebAuthn == "" || f.TOTP == f.WebAuthn {
		return auth.ErrInput
	}
	for _, endpoint := range []string{s.origin, f.Issuer, f.Authorization, f.Token, f.JWKS} {
		u, e := url.Parse(endpoint)
		if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
			return auth.ErrInput
		}
	}
	f.client = &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	f.oauth = oauth2.Config{ClientID: f.ClientID, ClientSecret: f.ClientSecret, RedirectURL: s.origin + "/api/v1/oidc/callback", Scopes: []string{oidc.ScopeOpenID}, Endpoint: oauth2.Endpoint{AuthURL: f.Authorization, TokenURL: f.Token, AuthStyle: oauth2.AuthStyleInHeader}}
	keys := oidc.NewRemoteKeySet(oidc.ClientContext(context.Background(), f.client), f.JWKS)
	f.verify = oidc.NewVerifier(f.Issuer, keys, &oidc.Config{ClientID: f.ClientID, SupportedSigningAlgs: []string{"RS256", "ES256"}})
	s.federated = &f
	return nil
}
func (f *federation) assurance(method string) string {
	switch method {
	case "totp":
		return f.TOTP
	case "webauthn":
		return f.WebAuthn
	}
	return ""
}
func (f *federation) challengeKey(state, cookie string) string {
	return fmt.Sprintf("bbh:oidc:%x", sha256.Sum256([]byte(f.Issuer+"\x00"+f.ClientID+"\x00"+state+"\x00"+cookie)))
}
func challengeBinding(value string, max int) *http.Cookie {
	return &http.Cookie{Name: challengeCookie, Value: value, Path: "/", MaxAge: max, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode}
}
func (s *Server) startFederation(w http.ResponseWriter, r *http.Request) {
	f := s.federated
	factor := r.URL.Query().Get("factor")
	if f == nil || r.Method != "GET" || f.assurance(factor) == "" {
		http.NotFound(w, r)
		return
	}
	c := loginChallenge{rand.Text(), oauth2.GenerateVerifier(), factor, time.Now().Unix()}
	state, browser := rand.Text(), rand.Text()
	body, _ := json.Marshal(c)
	if ok, e := s.redis.SetNX(r.Context(), f.challengeKey(state, browser), body, 5*time.Minute).Result(); e != nil || !ok {
		writeError(w, 503, "unavailable", "Sign-in temporarily unavailable.")
		return
	}
	http.SetCookie(w, challengeBinding(browser, 300))
	location := f.oauth.AuthCodeURL(state, oauth2.S256ChallengeOption(c.Verifier), oidc.Nonce(c.Nonce), oauth2.SetAuthURLParam("acr_values", f.assurance(factor)), oauth2.SetAuthURLParam("max_age", "0"), oauth2.SetAuthURLParam("prompt", "login"))
	http.Redirect(w, r, location, http.StatusSeeOther)
}
func (s *Server) finishFederation(w http.ResponseWriter, r *http.Request) {
	f := s.federated
	if f == nil || r.Method != "GET" {
		http.NotFound(w, r)
		return
	}
	fail := func() { http.Redirect(w, r, "/?oidc=failed", http.StatusSeeOther) }
	binding, e := r.Cookie(challengeCookie)
	q := r.URL.Query()
	if e != nil || len(q["state"]) != 1 || q.Get("state") == "" || binding.Value == "" {
		fail()
		return
	}
	ctx, cancel := context.WithTimeout(oidc.ClientContext(r.Context(), f.client), 15*time.Second)
	defer cancel()
	raw, e := s.redis.GetDel(ctx, f.challengeKey(q.Get("state"), binding.Value)).Bytes()
	var c loginChallenge
	if e != nil || json.Unmarshal(raw, &c) != nil {
		fail()
		return
	}
	http.SetCookie(w, challengeBinding("", -1))
	if len(q["code"]) != 1 || q.Get("code") == "" || q.Has("error") || q.Has("iss") && q.Get("iss") != f.Issuer {
		fail()
		return
	}
	tokens, e := f.oauth.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(c.Verifier))
	if e != nil {
		fail()
		return
	}
	signed, ok := tokens.Extra("id_token").(string)
	if !ok {
		fail()
		return
	}
	id, e := f.verify.Verify(ctx, signed)
	if e != nil || id.Issuer != f.Issuer || id.Subject == "" || id.Nonce != c.Nonce || c.Nonce == "" || len(id.Audience) != 1 {
		fail()
		return
	}
	var claims struct {
		ACR      string `json:"acr"`
		AuthTime int64  `json:"auth_time"`
		Party    string `json:"azp"`
	}
	now := time.Now()
	if id.Claims(&claims) != nil || claims.ACR == "" || claims.ACR != f.assurance(c.Factor) || claims.AuthTime < c.Created-5 || claims.AuthTime > now.Unix()+5 || claims.Party != "" && claims.Party != f.ClientID || id.IssuedAt.Unix() < c.Created-5 || id.IssuedAt.After(now.Add(5*time.Second)) {
		fail()
		return
	}
	expiry := now.Add(auth.SessionLifetime)
	if id.Expiry.Before(expiry) {
		expiry = id.Expiry
	}
	seconds := int(time.Until(expiry).Seconds())
	if seconds < 1 {
		fail()
		return
	}
	token, e := s.auth.FederatedSession(ctx, id.Issuer, id.Subject, c.Factor, expiry)
	if e != nil {
		fail()
		return
	}
	s.writeSessionCookie(w, token, seconds)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
