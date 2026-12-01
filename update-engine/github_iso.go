package update

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
)

// FetchISO downloads a specific published GitHub release. Only an ISO that
// matches its trusted, signed manifest becomes visible in the output directory.
func (g *GitHub) FetchISO(ctx context.Context, tag, output string, keys []ed25519.PublicKey) (Manifest, error) {
	if len(keys) == 0 {
		return Manifest{}, errors.New("a trusted release signing key is required")
	}
	version := strings.TrimPrefix(tag, "v")
	parsed, err := parseVersion(version)
	if err != nil {
		return Manifest{}, errors.New("expected a BBHyper release tag")
	}
	release, err := g.releaseByTag(ctx, tag)
	if err != nil {
		return Manifest{}, err
	}
	if release.ID <= 0 || release.Tag != tag || release.Draft || release.Prerelease != (len(parsed.prerelease) > 0) {
		return Manifest{}, errors.New("GitHub did not return the requested published release")
	}
	release.Assets, err = g.releaseAssets(ctx, release.ID)
	if err != nil {
		return Manifest{}, err
	}
	manifest, signature := release.asset(ManifestFile), release.asset(SignatureFile)
	if manifest.ID == 0 || signature.ID == 0 {
		return Manifest{}, errors.New("the GitHub release has no signed BBHyper manifest")
	}
	update, err := g.readRelease(ctx, manifest, signature, keys)
	if err != nil {
		return Manifest{}, err
	}
	if update.manifest.Version != version {
		return Manifest{}, errors.New("GitHub release tag differs from the signed version")
	}
	image := update.manifest.Artifacts[0]
	if err := materializeISO(ctx, output, image, func(out io.Writer) error {
		return g.copyReleaseISO(ctx, release, image, out)
	}); err != nil {
		return Manifest{}, err
	}
	return update.manifest, nil
}

func (g *GitHub) releaseAssets(ctx context.Context, id int64) ([]gitHubReleaseAsset, error) {
	var assets []gitHubReleaseAsset
	path := "/releases/" + strconv.FormatInt(id, 10) + "/assets?per_page=100&page="
	for page := 1; page <= 10; page++ {
		response, err := g.get(ctx, path+strconv.Itoa(page), gitHubJSON)
		if err != nil {
			return nil, err
		}
		data, err := readResponse(response.Body, maxReleaseResponse)
		response.Body.Close()
		if err != nil {
			return nil, err
		}
		var batch []gitHubReleaseAsset
		if err := json.Unmarshal(data, &batch); err != nil || batch == nil {
			return nil, errors.New("invalid GitHub release assets")
		}
		assets = append(assets, batch...)
		if len(assets) > 1000 {
			return nil, errors.New("GitHub release exceeds the asset limit")
		}
		if !strings.Contains(response.Header.Get("Link"), `rel="next"`) {
			return assets, nil
		}
	}
	return nil, errors.New("GitHub release exceeds the asset page limit")
}

func (g *GitHub) releaseByTag(ctx context.Context, tag string) (gitHubRelease, error) {
	response, err := g.get(ctx, "/releases/tags/"+url.PathEscape(tag), gitHubJSON)
	if err != nil {
		return gitHubRelease{}, err
	}
	defer response.Body.Close()
	data, err := readResponse(response.Body, maxReleaseResponse)
	if err != nil {
		return gitHubRelease{}, err
	}
	var release gitHubRelease
	if err := json.Unmarshal(data, &release); err != nil {
		return gitHubRelease{}, errors.New("invalid GitHub release response")
	}
	return release, nil
}

func (g *GitHub) copyReleaseISO(ctx context.Context, release gitHubRelease, image Asset, out io.Writer) error {
	parts := []Asset{image}
	if release.asset(Image).ID == 0 {
		var err error
		parts, err = imageParts(image.Size)
		if err != nil {
			return err
		}
	}
	// Validate the full remote layout before opening a potentially large stream.
	downloads := make([]gitHubReleaseAsset, 0, len(parts))
	for _, part := range parts {
		asset := release.asset(part.Name)
		if asset.ID == 0 || asset.Size != part.Size {
			return fmt.Errorf("GitHub asset %s is missing or differs from the expected size", part.Name)
		}
		downloads = append(downloads, asset)
	}
	for i, asset := range downloads {
		body, err := g.openAsset(ctx, asset)
		if err != nil {
			return err
		}
		err = copyISOStream(out, contextReader{ctx: ctx, reader: body}, parts[i])
		if closeErr := body.Close(); err != nil || closeErr != nil {
			return errors.Join(err, closeErr)
		}
	}
	return nil
}
