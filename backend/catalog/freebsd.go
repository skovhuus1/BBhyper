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
)

const (
	freeBSDIndex     = "https://www.freebsd.org/security/"
	freeBSDDirectory = "https://download.freebsd.org/releases/amd64/amd64/ISO-IMAGES/"
	freeBSDChecksums = "https://www.freebsd.org/releases/"
)

var (
	freeBSDVersion = regexp.MustCompile(`^[1-9][0-9]?\.[0-9]{1,2}$`)
	freeBSDISO     = regexp.MustCompile(`^FreeBSD-([1-9][0-9]?\.[0-9]{1,2})-RELEASE-amd64-(bootonly|disc1|dvd1)\.iso$`)
)

func validateFreeBSDSource(source definition) error {
	if source.ID != "freebsd-release" || source.Series != "release" || source.Base != freeBSDDirectory ||
		source.Index != freeBSDIndex || source.SupportPage != freeBSDIndex+"#sup" || source.Signature != "" ||
		!publisherFingerprint.MatchString(source.Fingerprint) || source.StandardUntil != "" || source.EndOfLife != "" ||
		source.RepositoryArch != "" || source.LTS || len(source.Releases) != 0 {
		return fmt.Errorf("invalid FreeBSD catalog definition %q", source.ID)
	}
	_, err := assets.ReadFile("trust/freebsd.gpg")
	return err
}

func freeBSDImage(source definition, filename string) (Image, bool) {
	match := freeBSDISO.FindStringSubmatch(filename)
	if match == nil {
		return Image{}, false
	}
	version := match[1]
	series, _, _ := strings.Cut(version, ".")
	image := Image{
		SourceID: source.ID, Product: "FreeBSD", Family: source.Family, Series: series, Version: version,
		Architecture: "amd64", Filename: filename, URL: source.Base + version + "/" + filename,
		Signer: source.Fingerprint, SupportPage: source.SupportPage, Unattended: "bsdinstall", Resources: Resources{2, 2048, 24},
	}
	switch match[2] {
	case "bootonly":
		image.Format = "netinst"
	case "disc1":
		image.Format = "disc"
	case "dvd1":
		image.Format = "dvd"
	}
	return image, true
}

type freeBSDRelease struct {
	version string
	eol     string
}

func supportedFreeBSDReleases(index []byte, now time.Time) []freeBSDRelease {
	seen := make(map[string]bool)
	var releases []freeBSDRelease
	for _, row := range publisherRows(index) {
		if len(row) != 4 {
			continue
		}
		version, ok := strings.CutPrefix(row[0], "releng/")
		if !ok || !freeBSDVersion.MatchString(version) || row[1] != version+"-RELEASE" || seen[version] {
			continue
		}
		released, releasedErr := time.Parse("January 2, 2006", row[2])
		end, endErr := time.Parse("January 2, 2006", row[3])
		if releasedErr != nil || endErr != nil || released.After(now.UTC()) || !end.After(now.UTC()) {
			continue
		}
		releases = append(releases, freeBSDRelease{version, end.Format(time.DateOnly)})
		seen[version] = true
	}
	slices.SortFunc(releases, func(a, b freeBSDRelease) int { return compareVersion(b.version, a.version) })
	return releases
}

func (s *Service) fetchFreeBSD(ctx context.Context, source definition) ([]Image, error) {
	index, err := metadata(ctx, s.client, source.Index)
	if err != nil {
		return nil, err
	}
	releases := supportedFreeBSDReleases(index, time.Now())
	if len(releases) == 0 || len(releases) > 10 {
		return nil, errors.New("invalid number of supported FreeBSD releases")
	}
	discovered := make([][]Image, len(releases))
	group, work := errgroup.WithContext(ctx)
	group.SetLimit(5)
	for i, release := range releases {
		group.Go(func() error {
			images, err := s.fetchFreeBSDRelease(work, source, release)
			discovered[i] = images
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	return slices.Concat(discovered...), nil
}

func (s *Service) fetchFreeBSDRelease(ctx context.Context, source definition, release freeBSDRelease) ([]Image, error) {
	name := "CHECKSUM.SHA256-FreeBSD-" + release.version + "-RELEASE-amd64.asc"
	signed, err := metadata(ctx, s.client, freeBSDChecksums+release.version+"R/checksums/"+name)
	if err != nil {
		return nil, err
	}
	plaintext, err := verifySignedManifest(ctx, s.verifier, source.Family, source.Fingerprint, signed, nil)
	if err != nil {
		return nil, err
	}
	records, err := readBSDChecksums(plaintext, func(name string) bool {
		image, ok := freeBSDImage(source, name)
		return ok && image.Version == release.version
	})
	if err != nil {
		return nil, err
	}
	var images []Image
	for name, record := range records {
		if record.digest == "" {
			continue
		}
		image, _ := freeBSDImage(source, name)
		image.SHA256, image.Bytes = record.digest, record.bytes
		image.StandardUntil, image.EndOfLife = release.eol, release.eol
		image.ID = image.catalogID()
		images = append(images, image)
	}
	if len(images) == 0 {
		return nil, errors.New("the FreeBSD signed manifest contains no supported ISO")
	}
	slices.SortFunc(images, func(a, b Image) int { return strings.Compare(a.Filename, b.Filename) })
	return images, nil
}
