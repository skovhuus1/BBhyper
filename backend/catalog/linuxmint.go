package catalog

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	mintIndex  = "https://linuxmint.com/download_all.php"
	mintMirror = "https://pub.linuxmint.io/"
)

var (
	mintVersion = regexp.MustCompile(`^[1-9][0-9]{0,2}(?:\.[0-9]{1,2})?$`)
	mintISO     = regexp.MustCompile(`^linuxmint-([1-9][0-9]{0,2}(?:\.[0-9]{1,2})?)-(cinnamon|mate|xfce)-64bit(-edge)?\.iso$`)
	lmdeISO     = regexp.MustCompile(`^lmde-([1-9][0-9]{0,2})-cinnamon-64bit\.iso$`)
	mintSupport = regexp.MustCompile(`supported until ([A-Z][a-z]+ [0-9]{4})\.`)
)

func validateMintSource(source definition) error {
	if source.ID != "linuxmint-"+source.Series || (source.Series != "stable" && source.Series != "lmde") ||
		source.Base != mintMirror || source.Index != mintIndex || source.SupportPage != mintIndex ||
		source.Signature != "sha256sum.txt.gpg" || !publisherFingerprint.MatchString(source.Fingerprint) ||
		!source.LTS || source.EndOfLife != "" || source.StandardUntil != "" || source.RepositoryArch != "" || len(source.Releases) != 0 {
		return fmt.Errorf("invalid Linux Mint catalog definition %q", source.ID)
	}
	_, err := assets.ReadFile("trust/linuxmint.gpg")
	return err
}

func mintImage(source definition, filename string) (Image, bool) {
	image := Image{
		SourceID: source.ID, Family: source.Family, Architecture: "amd64",
		Filename: filename, Signer: source.Fingerprint, LTS: true, SupportPage: source.SupportPage,
		Resources: Resources{2, 4096, 32},
	}
	if source.Series == "lmde" {
		match := lmdeISO.FindStringSubmatch(filename)
		if match == nil {
			return Image{}, false
		}
		image.Product, image.Series, image.Version, image.Format = "Linux Mint Debian Edition", match[1], match[1], "cinnamon"
		image.URL = source.Base + "debian/" + filename
		return image, true
	}
	match := mintISO.FindStringSubmatch(filename)
	if match == nil || (match[3] != "" && match[2] != "cinnamon") {
		return Image{}, false
	}
	image.Product, image.Version, image.Format = "Linux Mint", match[1], match[2]+match[3]
	image.Series, _, _ = strings.Cut(image.Version, ".")
	image.URL = source.Base + "stable/" + image.Version + "/" + filename
	return image, true
}

type mintRelease struct {
	version string
	until   string
}

func supportedMintReleases(source definition, index []byte, now time.Time) []mintRelease {
	latest := make(map[string]mintRelease)
	for _, cells := range publisherRows(index) {
		if len(cells) != 5 || !mintVersion.MatchString(cells[0]) || !strings.Contains(cells[4], "(LTS)") ||
			!strings.HasPrefix(cells[3], "Ubuntu ") && !strings.HasPrefix(cells[3], "Debian ") {
			continue
		}
		version := cells[0]
		isDebian := strings.HasPrefix(cells[3], "Debian ")
		if isDebian != (source.Series == "lmde") || (isDebian && strings.Contains(version, ".")) {
			continue
		}
		var until string
		if match := mintSupport.FindStringSubmatch(cells[4]); match != nil {
			date, err := time.Parse("January 2006", match[1])
			if err != nil {
				continue
			}
			until = date.Format("2006-01")
		}
		if (until == "" && !isDebian) || (until != "" && now.UTC().Format("2006-01") > until) {
			continue
		}
		series, _, _ := strings.Cut(version, ".")
		if isDebian {
			series = "lmde"
		}
		if compareVersion(version, latest[series].version) > 0 {
			latest[series] = mintRelease{version, until}
		}
	}
	releases := make([]mintRelease, 0, len(latest))
	for _, release := range latest {
		releases = append(releases, release)
	}
	slices.SortFunc(releases, func(a, b mintRelease) int { return compareVersion(b.version, a.version) })
	return releases
}

func (s *Service) fetchMint(ctx context.Context, source definition) ([]Image, error) {
	index, err := metadata(ctx, s.client, source.Index)
	if err != nil {
		return nil, err
	}
	releases := supportedMintReleases(source, index, time.Now())
	if len(releases) == 0 || len(releases) > 10 {
		return nil, errors.New("invalid number of supported Linux Mint releases")
	}
	type result struct {
		images []Image
		err    error
	}
	results := make([]result, len(releases))
	var group sync.WaitGroup
	for i, release := range releases {
		group.Go(func() { results[i].images, results[i].err = s.fetchMintRelease(ctx, source, release) })
	}
	group.Wait()
	var images []Image
	for _, entry := range results {
		if entry.err != nil {
			return nil, entry.err
		}
		images = append(images, entry.images...)
	}
	return images, nil
}

func (s *Service) fetchMintRelease(ctx context.Context, source definition, release mintRelease) ([]Image, error) {
	base := source.Base + "stable/" + release.version + "/"
	if source.Series == "lmde" {
		base = source.Base + "debian/"
	}
	manifest, err := metadata(ctx, s.client, base+"sha256sum.txt")
	if err != nil {
		return nil, err
	}
	signature, err := metadata(ctx, s.client, base+source.Signature)
	if err != nil {
		return nil, err
	}
	plaintext, err := verifySignedManifest(ctx, s.verifier, source.Family, source.Fingerprint, manifest, signature)
	if err != nil {
		return nil, err
	}
	discovered, err := candidates(source, plaintext)
	if err != nil {
		return nil, err
	}
	var images []Image
	for _, image := range discovered {
		if image.Version == release.version {
			image.StandardUntil = release.until
			images = append(images, image)
		}
	}
	if len(images) == 0 {
		return nil, errors.New("the signed Linux Mint manifest has no ISO for the selected version")
	}
	return images, nil
}
