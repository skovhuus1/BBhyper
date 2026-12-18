package update

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	gitHubAPI          = "https://api.github.com/repos/"
	gitHubJSON         = "application/vnd.github+json"
	gitHubAsset        = "application/octet-stream"
	gitHubVersion      = "2022-11-28"
	maxReleaseResponse = 16 * 1024 * 1024
)

var gitHubRepository = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100}$`)

var ErrReleaseChanged = errors.New("available update has changed; check the release again")
var ErrGitHubRateLimited = errors.New("GitHub release API rate limit reached")
var ErrReleaseFeedMissing = errors.New("release feed not found")

type GitHub struct {
	repository   string
	token        string
	client       *http.Client
	limitedUntil atomic.Int64
}

type GitHubUpdate struct {
	ID       string   `json:"id"`
	Tag      string   `json:"tag"`
	Notes    string   `json:"releaseNotes"`
	Manifest Manifest `json:"manifest"`
}

func NewGitHub(repository, token string) (*GitHub, error) {
	_, name, _ := strings.Cut(repository, "/")
	if !gitHubRepository.MatchString(repository) || name == "." || name == ".." {
		return nil, errors.New("expected a GitHub repository in owner/name form")
	}
	for _, character := range token {
		if character < 33 || character > 126 {
			return nil, errors.New("invalid GitHub access token")
		}
	}
	return &GitHub{
		repository: repository,
		token:      token,
		client:     &http.Client{CheckRedirect: checkGitHubRedirect},
	}, nil
}

func (g *GitHub) Check(ctx context.Context, policy Policy, keys []ed25519.PublicKey) (*GitHubUpdate, error) {
	candidate, err := g.latest(ctx, policy, keys)
	if err != nil || candidate == nil {
		return nil, err
	}
	return &GitHubUpdate{
		ID: candidate.update.id(), Tag: candidate.release.Tag,
		Notes: candidate.release.Body, Manifest: candidate.update.manifest,
	}, nil
}

// Fetch stages the latest approved release. An expected ID pins the action to
// the signed manifest shown by an earlier check.
func (g *GitHub) Fetch(ctx context.Context, directory string, policy Policy, keys []ed25519.PublicKey, expectedID string) (*StagedUpdate, error) {
	if expectedID != "" && !ValidID(expectedID) {
		return nil, errors.New("invalid expected update ID")
	}
	candidate, err := g.latest(ctx, policy, keys)
	if err != nil {
		return nil, err
	}
	if expectedID != "" && (candidate == nil || candidate.update.id() != expectedID) {
		return nil, ErrReleaseChanged
	}
	if candidate == nil {
		return nil, nil
	}
	result, err := stageVerified(ctx, directory, candidate.update, keys, func() (io.ReadCloser, error) {
		body, err := g.openAsset(ctx, candidate.pkg)
		if errors.Is(err, ErrGitHubRateLimited) && g.token == "" && candidate.pkg.publicURL == "" {
			return g.openAsset(ctx, g.publicPackage(candidate.release.Tag, candidate.update))
		}
		return body, err
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

type gitHubRelease struct {
	ID         int64                `json:"id"`
	Tag        string               `json:"tag_name"`
	Draft      bool                 `json:"draft"`
	Prerelease bool                 `json:"prerelease"`
	Body       string               `json:"body"`
	Assets     []gitHubReleaseAsset `json:"assets"`
}

type gitHubReleaseAsset struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	State     string `json:"state"`
	Size      int64  `json:"size"`
	publicURL string
}

func (r gitHubRelease) asset(name string) gitHubReleaseAsset {
	for _, asset := range r.Assets {
		if asset.Name == name && asset.State == "uploaded" && asset.ID > 0 && asset.Size > 0 {
			return asset
		}
	}
	return gitHubReleaseAsset{}
}

type gitHubCandidate struct {
	release gitHubRelease
	update  signedUpdate
	pkg     gitHubReleaseAsset
}

func (g *GitHub) latest(ctx context.Context, policy Policy, keys []ed25519.PublicKey) (*gitHubCandidate, error) {
	if len(keys) == 0 {
		return nil, errors.New("a trusted release signing key is required")
	}
	current, err := parseVersion(policy.InstalledVersion)
	if err != nil {
		return nil, errors.New("installed BBHyper version is missing or invalid")
	}
	channel := policy.configuredChannel()
	if !ValidChannel(channel) {
		return nil, errors.New("invalid BBHyper update channel")
	}
	candidate, err := g.latestAPI(ctx, current, channel, keys)
	if errors.Is(err, ErrGitHubRateLimited) && g.token == "" {
		return g.latestPublic(ctx, current, channel, keys)
	}
	return candidate, err
}

func (g *GitHub) latestAPI(ctx context.Context, current semanticVersion, channel string, keys []ed25519.PublicKey) (*gitHubCandidate, error) {
	releases, err := g.eligibleReleases(ctx, current, channel != "stable")
	if err != nil {
		return nil, err
	}
	for _, release := range releases {
		manifest, signature, pkg := release.asset(ManifestFile), release.asset(SignatureFile), release.asset(Package)
		if manifest.ID == 0 || signature.ID == 0 || pkg.ID == 0 {
			continue
		}
		update, err := g.readRelease(ctx, manifest, signature, keys)
		if err != nil {
			return nil, fmt.Errorf("verify GitHub release %s: %w", release.Tag, err)
		}
		if update.manifest.Version != strings.TrimPrefix(release.Tag, "v") {
			return nil, errors.New("GitHub release tag differs from the signed version")
		}
		if update.manifest.Channel != channel {
			continue
		}
		if pkg.Size != update.packageAsset().Size {
			return nil, errors.New("GitHub package size differs from the signed manifest")
		}
		return &gitHubCandidate{release: release, update: update, pkg: pkg}, nil
	}
	return nil, nil
}

func (g *GitHub) eligibleReleases(ctx context.Context, current semanticVersion, prerelease bool) ([]gitHubRelease, error) {
	type orderedRelease struct {
		release gitHubRelease
		version semanticVersion
	}
	var candidates []orderedRelease
	for page := 1; ; page++ {
		releases, next, err := g.releasePage(ctx, page)
		if err != nil {
			return nil, err
		}
		for _, release := range releases {
			if release.Draft || release.Prerelease != prerelease {
				continue
			}
			version, err := parseVersion(strings.TrimPrefix(release.Tag, "v"))
			if err == nil && (len(version.prerelease) > 0) == prerelease && compareVersions(version, current) > 0 {
				candidates = append(candidates, orderedRelease{release, version})
			}
		}
		if !next {
			break
		}
	}
	slices.SortStableFunc(candidates, func(a, b orderedRelease) int { return compareVersions(b.version, a.version) })
	eligible := make([]gitHubRelease, 0, len(candidates))
	for _, candidate := range candidates {
		eligible = append(eligible, candidate.release)
	}
	return eligible, nil
}

func (g *GitHub) releasePage(ctx context.Context, page int) ([]gitHubRelease, bool, error) {
	response, err := g.get(ctx, "/releases?per_page=30&page="+strconv.Itoa(page), gitHubJSON)
	if err != nil {
		return nil, false, err
	}
	defer response.Body.Close()
	data, err := readResponse(response.Body, maxReleaseResponse)
	if err != nil {
		return nil, false, err
	}
	var releases []gitHubRelease
	if err := json.Unmarshal(data, &releases); err != nil || releases == nil {
		return nil, false, errors.New("invalid GitHub Releases response")
	}
	next := strings.Contains(response.Header.Get("Link"), `rel="next"`)
	return releases, next, nil
}

func (g *GitHub) readRelease(ctx context.Context, manifest, signature gitHubReleaseAsset, keys []ed25519.PublicKey) (signedUpdate, error) {
	payload, err := g.readAsset(ctx, manifest, maxManifestSize)
	if err != nil {
		return signedUpdate{}, err
	}
	signed, err := g.readAsset(ctx, signature, maxSignatureSize)
	if err != nil {
		return signedUpdate{}, err
	}
	return verifySignedUpdate(payload, signed, keys)
}

func (g *GitHub) readAsset(ctx context.Context, asset gitHubReleaseAsset, limit int64) ([]byte, error) {
	if asset.Size > limit {
		return nil, fmt.Errorf("GitHub %s exceeds the release metadata size limit", asset.Name)
	}
	body, err := g.openAsset(ctx, asset)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	data, err := readResponse(body, asset.Size)
	if err == nil && int64(len(data)) != asset.Size {
		err = fmt.Errorf("GitHub %s does not match the listed size", asset.Name)
	}
	return data, err
}

func (g *GitHub) openAsset(ctx context.Context, asset gitHubReleaseAsset) (io.ReadCloser, error) {
	var response *http.Response
	var err error
	if asset.publicURL != "" {
		response, err = g.request(ctx, asset.publicURL, gitHubAsset, false)
	} else {
		response, err = g.get(ctx, "/releases/assets/"+strconv.FormatInt(asset.ID, 10), gitHubAsset)
	}
	if err != nil {
		return nil, err
	}
	if response.ContentLength >= 0 && response.ContentLength != asset.Size {
		response.Body.Close()
		return nil, fmt.Errorf("GitHub %s does not match the listed size", asset.Name)
	}
	return response.Body, nil
}

func (g *GitHub) get(ctx context.Context, path, accept string) (*http.Response, error) {
	if time.Now().Unix() < g.limitedUntil.Load() {
		return nil, ErrGitHubRateLimited
	}
	return g.request(ctx, gitHubAPI+g.repository+path, accept, true)
}

func (g *GitHub) request(ctx context.Context, url, accept string, api bool) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, errors.New("could not construct a GitHub release request")
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("Accept-Encoding", "identity")
	if api {
		req.Header.Set("X-GitHub-Api-Version", gitHubVersion)
		if g.token != "" {
			req.Header.Set("Authorization", "Bearer "+g.token)
		}
	}
	response, err := g.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, errGitHubRedirect) {
			return nil, errGitHubRedirect
		}
		// Transport errors can include the full pre-signed CDN URL.
		return nil, errors.New("GitHub release request failed")
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		if api && response.StatusCode == http.StatusNotFound && strings.HasSuffix(req.URL.Path, "/releases") && req.URL.Query().Get("page") == "1" {
			return nil, ErrReleaseFeedMissing
		}
		if api && (response.StatusCode == http.StatusTooManyRequests || response.StatusCode == http.StatusForbidden &&
			(response.Header.Get("X-RateLimit-Remaining") == "0" || response.Header.Get("Retry-After") != "")) {
			g.rememberRateLimit(response.Header, time.Now())
			return nil, ErrGitHubRateLimited
		}
		if !api && response.StatusCode == http.StatusNotFound {
			return nil, errGitHubPublicMissing
		}
		return nil, fmt.Errorf("GitHub release request returned HTTP %d", response.StatusCode)
	}
	return response, nil
}

func (g *GitHub) rememberRateLimit(headers http.Header, now time.Time) {
	reset, _ := strconv.ParseInt(headers.Get("X-RateLimit-Reset"), 10, 64)
	wait, _ := strconv.ParseInt(headers.Get("Retry-After"), 10, 32)
	until := max(reset, now.Unix()+wait)
	if until <= now.Unix() {
		until = now.Add(time.Minute).Unix()
	}
	for previous := g.limitedUntil.Load(); until > previous; previous = g.limitedUntil.Load() {
		if g.limitedUntil.CompareAndSwap(previous, until) {
			return
		}
	}
}

var errGitHubRedirect = errors.New("GitHub release redirected outside its HTTPS asset hosts")

func checkGitHubRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > 3 || via[0].Header.Get("Accept") != gitHubAsset ||
		req.URL.Scheme != "https" || req.URL.User != nil || (req.URL.Port() != "" && req.URL.Port() != "443") {
		return errGitHubRedirect
	}
	switch strings.ToLower(req.URL.Hostname()) {
	case "release-assets.githubusercontent.com", "objects.githubusercontent.com", "github-releases.githubusercontent.com":
	default:
		return errGitHubRedirect
	}
	req.Header.Del("Authorization")
	req.Header.Del("Referer")
	req.Header.Del("X-GitHub-Api-Version")
	return nil
}

func readResponse(source io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(source, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || int64(len(data)) > limit {
		return nil, errors.New("invalid GitHub release response size")
	}
	return data, nil
}
