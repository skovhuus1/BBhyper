package update

import (
	"context"
	"crypto/ed25519"
	"encoding/xml"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

const gitHubWeb = "https://github.com/"
const gitHubAtom = "application/atom+xml"
const maxGitHubFeedSize = 2 * 1024 * 1024

var errGitHubPublicMissing = errors.New("public GitHub release resource not found")

type gitHubFeed struct {
	XMLName xml.Name          `xml:"http://www.w3.org/2005/Atom feed"`
	Entries []gitHubFeedEntry `xml:"entry"`
}

type gitHubFeedEntry struct {
	Links []struct {
		Rel  string `xml:"rel,attr"`
		Href string `xml:"href,attr"`
	} `xml:"link"`
	Content struct {
		Type string `xml:"type,attr"`
		Text string `xml:",chardata"`
	} `xml:"content"`
}

func (g *GitHub) latestPublic(ctx context.Context, current semanticVersion, channel string, keys []ed25519.PublicKey) (*gitHubCandidate, error) {
	response, err := g.request(ctx, gitHubWeb+g.repository+"/releases.atom", gitHubAtom, false)
	if errors.Is(err, errGitHubPublicMissing) {
		return nil, ErrGitHubRateLimited
	}
	if err != nil {
		return nil, err
	}
	raw, err := readResponse(response.Body, maxGitHubFeedSize)
	response.Body.Close()
	if err != nil {
		return nil, err
	}
	var feed gitHubFeed
	if err := xml.Unmarshal(raw, &feed); err != nil {
		return nil, errors.New("invalid public GitHub releases feed")
	}

	type orderedRelease struct {
		tag     string
		version semanticVersion
		entry   gitHubFeedEntry
	}
	var releases []orderedRelease
	for _, entry := range feed.Entries {
		tag := entry.tag(g.repository)
		version, err := parseVersion(strings.TrimPrefix(tag, "v"))
		if err == nil && (len(version.prerelease) == 0) == (channel == "stable") && compareVersions(version, current) > 0 {
			releases = append(releases, orderedRelease{tag, version, entry})
		}
	}
	slices.SortStableFunc(releases, func(a, b orderedRelease) int { return compareVersions(b.version, a.version) })
	for _, candidate := range releases {
		base := g.publicReleaseDirectory(candidate.tag)
		update, err := g.readPublicRelease(ctx, base, keys)
		if errors.Is(err, errGitHubPublicMissing) {
			continue // The feed may briefly retain deleted or incompletely published releases.
		}
		if err != nil {
			return nil, fmt.Errorf("verify GitHub release %s: %w", candidate.tag, err)
		}
		if update.manifest.Version != strings.TrimPrefix(candidate.tag, "v") {
			return nil, errors.New("GitHub release tag differs from the signed version")
		}
		if update.manifest.Channel != channel {
			continue
		}
		return &gitHubCandidate{
			release: gitHubRelease{Tag: candidate.tag, Body: candidate.entry.notes()},
			update:  update,
			pkg:     g.publicPackage(candidate.tag, update),
		}, nil
	}
	return nil, nil
}

func (g *GitHub) publicReleaseDirectory(tag string) string {
	return gitHubWeb + g.repository + "/releases/download/" + url.PathEscape(tag) + "/"
}

func (g *GitHub) publicPackage(tag string, update signedUpdate) gitHubReleaseAsset {
	pkg := update.packageAsset()
	return gitHubReleaseAsset{Name: pkg.Name, Size: pkg.Size, publicURL: g.publicReleaseDirectory(tag) + Package}
}

func (entry gitHubFeedEntry) tag(repository string) string {
	for _, link := range entry.Links {
		if link.Rel != "alternate" && link.Rel != "" {
			continue
		}
		u, err := url.Parse(link.Href)
		if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "github.com") || u.User != nil ||
			u.RawQuery != "" || u.Fragment != "" {
			continue
		}
		prefix, tag, _ := strings.Cut(u.Path, "/releases/tag/")
		if strings.EqualFold(prefix, "/"+repository) {
			return tag
		}
	}
	return ""
}

func (entry gitHubFeedEntry) notes() string {
	if entry.Content.Type != "html" {
		return entry.Content.Text
	}
	parser := html.NewTokenizer(strings.NewReader(entry.Content.Text))
	var out strings.Builder
	for {
		switch parser.Next() {
		case html.ErrorToken:
			return strings.TrimSpace(out.String())
		case html.TextToken:
			out.Write(parser.Text())
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			tag, _ := parser.TagName()
			switch string(tag) {
			case "br", "p", "h2", "h3", "li":
				out.WriteByte('\n')
			}
		}
	}
}

func (g *GitHub) readPublicRelease(ctx context.Context, base string, keys []ed25519.PublicKey) (signedUpdate, error) {
	read := func(name string, limit int64) ([]byte, error) {
		response, err := g.request(ctx, base+name, gitHubAsset, false)
		if err != nil {
			return nil, err
		}
		defer response.Body.Close()
		return readResponse(response.Body, limit)
	}
	manifest, err := read(ManifestFile, maxManifestSize)
	if err != nil {
		return signedUpdate{}, err
	}
	signature, err := read(SignatureFile, maxSignatureSize)
	if err != nil {
		return signedUpdate{}, err
	}
	return verifySignedUpdate(manifest, signature, keys)
}
