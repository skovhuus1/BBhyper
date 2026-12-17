package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

type session struct {
	Server, Cookie   string
	csrf, actor, org string
}
type requirements struct {
	Failures int      `json:"vdevFailures"`
	Media    string   `json:"media"`
	Free     int      `json:"minimumFreeGiB"`
	Pools    []string `json:"poolGuids,omitempty"`
}
type policy struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	Revision     int          `json:"revision"`
	Requirements requirements `json:"requirements"`
	Auto         bool         `json:"automaticBalancing,omitempty"`
}
type result struct {
	Changed      bool    `json:"changed"`
	Actor        string  `json:"actor"`
	Organization string  `json:"organization"`
	Policy       *policy `json:"policy"`
}

var idPattern = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
var transport = http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

const cookieName = "__Host-bbhyper-session"

func (s *session) call(ctx context.Context, method, path string, body, out any) error {
	u, err := url.Parse(s.Server)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || s.Server != "https://"+u.Host {
		return errors.New("invalid BBHyper HTTPS origin")
	}
	var data []byte
	if body != nil {
		data, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, s.Server+"/api/v1/"+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Origin", s.Server)
	req.Header.Set("Content-Type", "application/json")
	if s.Cookie != "" {
		req.AddCookie(&http.Cookie{Name: cookieName, Value: s.Cookie})
	}
	if s.csrf != "" {
		req.Header.Set("X-CSRF-Token", s.csrf)
	}
	resp, err := transport.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 204 && out == nil {
		if path == "login" {
			for _, c := range resp.Cookies() {
				if c.Name == cookieName && c.Secure && c.Value != "" {
					s.Cookie = c.Value
					return nil
				}
			}
			return errors.New("missing secure session")
		}
		return nil
	}
	if resp.StatusCode != 200 || out == nil {
		return fmt.Errorf("BBHyper %s %s HTTP %d", method, path, resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(out)
}
func (s *session) identify(ctx context.Context) error {
	var info struct {
		User      struct{ ID, OrganizationID string }
		CSRFToken string
	}
	if err := s.call(ctx, "GET", "session", nil, &info); err != nil {
		return err
	}
	if info.User.ID == "" || info.User.OrganizationID == "" || info.CSRFToken == "" {
		return errors.New("invalid session")
	}
	s.csrf, s.actor, s.org = info.CSRFToken, info.User.ID, info.User.OrganizationID
	return nil
}
func connect(ctx context.Context) (*session, error) {
	path := os.Getenv("BBHYPER_SESSION_FILE")
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > 16384 {
		return nil, errors.New("set BBHYPER_SESSION_FILE to a private 0600 session file")
	}
	b, err := os.ReadFile(path)
	s := new(session)
	if err != nil || json.Unmarshal(b, s) != nil || s.Cookie == "" {
		return nil, errors.New("invalid credential file")
	}
	return s, s.identify(ctx)
}
func (s *session) get(ctx context.Context, id string) (*policy, error) {
	if !idPattern.MatchString(id) {
		return nil, errors.New("invalid policy UUID")
	}
	var list []policy
	if err := s.call(ctx, "GET", "storage-policies", nil, &list); err != nil {
		return nil, err
	}
	for _, p := range list {
		if p.ID == id {
			slices.Sort(p.Requirements.Pools)
			return &p, nil
		}
	}
	return nil, nil
}
func (s *session) reconcile(ctx context.Context, want policy, absent, check bool, revision int) (result, error) {
	got, err := s.get(ctx, want.ID)
	r := result{Actor: s.actor, Organization: s.org, Policy: got}
	if err != nil {
		return r, err
	}
	want.Revision = 0
	if got != nil {
		want.Revision = got.Revision
	}
	if revision >= 0 && want.Revision != revision {
		return r, errors.New("policy changed since plan")
	}
	if absent {
		if got == nil {
			return r, nil
		}
		r.Changed = true
		if check {
			return r, nil
		}
		err = s.call(ctx, "DELETE", fmt.Sprintf("storage-policies/%s?revision=%d", want.ID, got.Revision), nil, nil)
		r.Policy = nil
		return r, err
	}
	want.Name = strings.TrimSpace(want.Name)
	q := want.Requirements
	slices.Sort(q.Pools)
	if want.Name == "" || q.Free < 0 || q.Failures < 0 || q.Failures > 3 || (q.Media != "any" && q.Media != "solid-state") || (want.Auto && q.Free == 0) {
		return r, errors.New("invalid policy requirements")
	}
	if got != nil && got.Name == want.Name && got.Auto == want.Auto && got.Requirements.Media == q.Media && got.Requirements.Failures == q.Failures && got.Requirements.Free == q.Free && slices.Equal(got.Requirements.Pools, q.Pools) {
		return r, nil
	}
	r.Changed = true
	r.Policy = &want
	if check {
		return r, nil
	}
	var saved policy
	err = s.call(ctx, "PUT", "storage-policies/"+want.ID, want, &saved)
	if err == nil && (saved.ID != want.ID || saved.Revision != want.Revision+1) {
		return r, errors.New("policy receipt mismatch")
	}
	r.Policy = &saved
	return r, err
}
