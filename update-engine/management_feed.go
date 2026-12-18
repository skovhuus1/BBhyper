package update

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const feedPath = "/api/v1/distribution/"

type announcement struct {
	Payload   []byte `json:"manifest"`
	Signature []byte `json:"signature"`
	Notes     string `json:"notes"`
}

type ManagementFeed struct {
	base   string
	client *http.Client
}

var errDistribution = errors.New("BBHyper distribution service unavailable")

func NewManagementFeed(origin string) (*ManagementFeed, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Path != "" && u.Path != "/" {
		return nil, errDistribution
	}
	return &ManagementFeed{base: "https://" + u.Host + feedPath, client: &http.Client{
		Timeout: time.Hour, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (f *ManagementFeed) get(ctx context.Context, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", f.base+path, nil)
	if err != nil {
		return nil, errDistribution
	}
	req.Header.Set("Accept-Encoding", "identity")
	res, err := f.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errDistribution
	}
	return res, nil
}

func (f *ManagementFeed) latest(ctx context.Context, p Policy, keys []ed25519.PublicKey) (*signedUpdate, string, error) {
	channel := p.configuredChannel()
	if !ValidChannel(channel) || !ValidVersion(p.InstalledVersion) || len(keys) == 0 {
		return nil, "", errDistribution
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	res, err := f.get(ctx, channel+"/latest")
	if err != nil {
		return nil, "", err
	}
	defer res.Body.Close()
	if res.StatusCode == 204 {
		return nil, "", nil
	}
	if res.StatusCode != 200 {
		return nil, "", errDistribution
	}
	raw, err := readResponse(res.Body, 2<<20)
	var a announcement
	if err != nil || json.Unmarshal(raw, &a) != nil || len(a.Payload) > maxManifestSize {
		return nil, "", errDistribution
	}
	signed, err := verifySignedUpdate(a.Payload, a.Signature, keys)
	if err != nil {
		return nil, "", err
	}
	if signed.manifest.Channel != channel {
		return nil, "", errDistribution
	}
	if VersionAtLeast(p.InstalledVersion, signed.manifest.Version) {
		return nil, "", nil
	}
	if err = p.check(signed.manifest); err != nil {
		return nil, "", err
	}
	return &signed, a.Notes, nil
}

func (f *ManagementFeed) Check(ctx context.Context, p Policy, keys []ed25519.PublicKey) (*GitHubUpdate, error) {
	s, notes, err := f.latest(ctx, p, keys)
	if err != nil || s == nil {
		return nil, err
	}
	return &GitHubUpdate{ID: s.id(), Tag: "v" + s.manifest.Version, Manifest: s.manifest, Notes: strings.TrimSpace(notes)}, nil
}

func (f *ManagementFeed) Fetch(ctx context.Context, dir string, p Policy, keys []ed25519.PublicKey, id string) (*StagedUpdate, error) {
	s, _, err := f.latest(ctx, p, keys)
	if err != nil {
		return nil, err
	}
	if s == nil || s.id() != id {
		return nil, ErrReleaseChanged
	}
	result, err := stageVerified(ctx, dir, *s, keys, func() (io.ReadCloser, error) {
		res, err := f.get(ctx, s.manifest.Channel+"/packages/"+id)
		if err != nil {
			return nil, err
		}
		if res.StatusCode != 200 || res.ContentLength >= 0 && res.ContentLength != s.packageAsset().Size {
			res.Body.Close()
			if res.StatusCode == 409 {
				return nil, ErrReleaseChanged
			}
			return nil, errDistribution
		}
		return res.Body, nil
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}
