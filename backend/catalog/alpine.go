package catalog

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
	"virtualization-platform/backend/media"
)

const (
	alpineIndex  = "https://www.alpinelinux.org/releases/"
	alpineMirror = "https://dl-cdn.alpinelinux.org/alpine/"
)

var (
	alpineBranch  = regexp.MustCompile(`^v[1-9][0-9]?\.[0-9]{1,3}$`)
	alpineVersion = regexp.MustCompile(`\b[1-9][0-9]?\.[0-9]{1,3}\.[0-9]{1,4}\b`)
	alpineISO     = regexp.MustCompile(`^alpine-(standard|extended|virt|xen)-([1-9][0-9]?\.[0-9]{1,3}\.[0-9]{1,4})-x86_64\.iso$`)
	alpineEOL     = regexp.MustCompile(`\b[0-9]{4}-[0-9]{2}-[0-9]{2}\b`)
	alpineFormats = []string{"standard", "extended", "virt", "xen"}
)

func validateAlpineSource(source definition) error {
	if source.ID != "alpine-stable" || source.Series != "stable" || source.Base != alpineMirror ||
		source.Index != alpineIndex || source.SupportPage != alpineIndex ||
		source.Signature != ".asc" || source.Fingerprint != media.AlpineISOSigner ||
		source.LTS || source.EndOfLife != "" || source.StandardUntil != "" || source.RepositoryArch != "" || len(source.Releases) != 0 {
		return fmt.Errorf("invalid Alpine Linux catalog definition %q", source.ID)
	}
	return nil
}

func alpineImage(source definition, filename string) (Image, bool) {
	match := alpineISO.FindStringSubmatch(filename)
	if match == nil {
		return Image{}, false
	}
	format, version := match[1], match[2]
	series := version[:strings.LastIndexByte(version, '.')]
	image := Image{
		SourceID: source.ID, Product: "Alpine Linux", Family: source.Family, Architecture: "amd64",
		Filename: filename, Version: version, Series: series, Format: format, Signer: source.Fingerprint,
		URL:         source.Base + "v" + series + "/releases/x86_64/" + filename,
		SupportPage: source.SupportPage, Unattended: "setup-alpine", Resources: Resources{1, 1024, 8}, SignatureOnHost: true,
	}
	if format == "extended" || format == "xen" {
		image.Resources = Resources{2, 2048, 16}
	}
	return image, true
}

type alpineRelease struct {
	version string
	until   string
	scope   string
}

func supportedAlpineReleases(index []byte, now time.Time) []alpineRelease {
	latest := make(map[string]alpineRelease)
	for _, row := range publisherRows(index) {
		if len(row) != 6 || !alpineBranch.MatchString(row[0]) {
			continue
		}
		scope := row[5]
		if scope != "main" && scope != "main and community" {
			continue
		}
		until := alpineEOL.FindString(row[4])
		if _, err := time.Parse(time.DateOnly, until); err != nil || catalogDateReached(until, now) {
			continue
		}
		series := strings.TrimPrefix(row[0], "v")
		for _, version := range alpineVersion.FindAllString(row[3], -1) {
			if matchesSeries(series, version) && compareVersion(version, latest[series].version) > 0 {
				latest[series] = alpineRelease{version, until, scope}
			}
		}
	}
	releases := make([]alpineRelease, 0, len(latest))
	for _, release := range latest {
		releases = append(releases, release)
	}
	slices.SortFunc(releases, func(a, b alpineRelease) int { return compareVersion(b.version, a.version) })
	return releases
}

func (s *Service) fetchAlpine(ctx context.Context, source definition) ([]Image, error) {
	index, err := metadata(ctx, s.client, source.Index)
	if err != nil {
		return nil, err
	}
	releases := supportedAlpineReleases(index, time.Now())
	if len(releases) == 0 || len(releases) > 10 {
		return nil, errors.New("invalid number of supported Alpine Linux branches")
	}
	images := make([]Image, 0, len(releases)*len(alpineFormats))
	for _, release := range releases {
		for _, format := range alpineFormats {
			image, ok := alpineImage(source, "alpine-"+format+"-"+release.version+"-x86_64.iso")
			if !ok {
				return nil, errors.New("invalid ISO reference in the Alpine Linux release index")
			}
			image.StandardUntil, image.EndOfLife, image.SupportScope = release.until, release.until, release.scope
			images = append(images, image)
		}
	}
	group, work := errgroup.WithContext(ctx)
	group.SetLimit(8)
	for i := range images {
		group.Go(func() error { return s.fetchAlpineSignature(work, source, &images[i]) })
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	return images, nil
}

func (s *Service) fetchAlpineSignature(ctx context.Context, source definition, image *Image) error {
	checksum, err := metadata(ctx, s.client, image.URL+".sha256")
	if err != nil {
		return err
	}
	fields := strings.Fields(string(checksum))
	if len(fields) != 2 || strings.TrimPrefix(fields[1], "*") != image.Filename || !media.ValidChecksum(fields[0]) {
		return errors.New("invalid Alpine Linux ISO checksum")
	}
	signature, err := metadata(ctx, s.client, image.URL+source.Signature)
	if err != nil {
		return err
	}
	image.Signature = &media.PublisherSignature{Fingerprint: source.Fingerprint, OpenPGP: signature}
	if !image.Signature.Valid() {
		return errors.New("invalid Alpine Linux ISO signature encoding")
	}
	image.SHA256 = fields[0]
	image.ID = image.catalogID()
	return nil
}
