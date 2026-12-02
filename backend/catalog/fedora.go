package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"

	"virtualization-platform/backend/media"
)

const (
	fedoraBase      = "https://dl.fedoraproject.org/pub/fedora/linux/releases/"
	fedoraDiscovery = "https://fedoraproject.org/releases.json"
	fedoraPublished = "https://download.fedoraproject.org/pub/fedora/linux/releases/"
)

var (
	fedoraSeries    = regexp.MustCompile(`^[1-9][0-9]{1,2}$`)
	fedoraServerISO = regexp.MustCompile(`^Fedora-Server-(dvd|netinst)-x86_64-([1-9][0-9]{1,2})-([0-9]+\.[0-9]+)\.iso$`)
	fedoraLiveISO   = regexp.MustCompile(`^Fedora-Workstation-Live-([1-9][0-9]{1,2})-([0-9]+\.[0-9]+)\.x86_64\.iso$`)
)

func validateFedoraSource(source definition) error {
	if source.ID != "fedora" || source.Base != fedoraBase || source.Index != fedoraDiscovery ||
		source.SupportPage != "https://docs.fedoraproject.org/en-US/releases/lifecycle/" ||
		source.Series != "" || source.Signature != "" || source.StandardUntil != "" || source.LTS || len(source.Releases) == 0 ||
		source.Fingerprint != "" || source.RepositoryArch != "" || source.EndOfLife != "" {
		return errors.New("invalid Fedora catalog definition")
	}
	for series, release := range source.Releases {
		_, dateErr := time.Parse(time.DateOnly, release.SupportUntil)
		if !fedoraSeries.MatchString(series) || !publisherFingerprint.MatchString(release.Fingerprint) ||
			(release.SupportUntil != "" && dateErr != nil) {
			return fmt.Errorf("invalid Fedora release definition %q", series)
		}
	}
	if _, err := assets.ReadFile("trust/fedora.gpg"); err != nil {
		return err
	}
	return nil
}

func fedoraImage(source definition, filename string) (Image, string, bool) {
	var edition, series, build, format string
	var resources Resources
	if match := fedoraServerISO.FindStringSubmatch(filename); match != nil {
		edition, format, series, build = "Server", match[1], match[2], match[3]
		resources = Resources{2, 2048, 24}
	} else if match := fedoraLiveISO.FindStringSubmatch(filename); match != nil {
		edition, format, series, build = "Workstation", "live", match[1], match[2]
		resources = Resources{2, 4096, 32}
	} else {
		return Image{}, "", false
	}
	release, ok := source.Releases[series]
	if !ok {
		return Image{}, "", false
	}
	dir := source.Base + series + "/" + edition + "/x86_64/iso/"
	return Image{
		SourceID: source.ID, Product: "Fedora " + edition, Family: "fedora", Series: series, Version: series,
		Architecture: "amd64", Filename: filename, URL: dir + filename, Signer: release.Fingerprint,
		StandardUntil: release.SupportUntil, SupportPage: source.SupportPage, Unattended: "Kickstart", Format: format, Resources: resources,
	}, dir + "Fedora-" + edition + "-" + series + "-" + build + "-x86_64-CHECKSUM", true
}

type fedoraRelease struct {
	Version string      `json:"version"`
	Arch    string      `json:"arch"`
	Variant string      `json:"variant"`
	Link    string      `json:"link"`
	SHA256  string      `json:"sha256"`
	Size    json.Number `json:"size"`
}

type fedoraEntry struct {
	image    Image
	checksum string
}

func fedoraEntries(source definition, body []byte, now time.Time) ([]fedoraEntry, error) {
	var releases []fedoraRelease
	if err := json.Unmarshal(body, &releases); err != nil {
		return nil, err
	}
	var result []fedoraEntry
	seen := map[string]Image{}
	for _, release := range releases {
		if release.Arch != "x86_64" || release.Variant != "Server" && release.Variant != "Workstation" {
			continue
		}
		image, checksum, ok := fedoraImage(source, path.Base(release.Link))
		if !ok || image.Version != release.Version || image.Product != "Fedora "+release.Variant || catalogDateReached(image.StandardUntil, now) {
			continue
		}
		catalogURL := fedoraPublished + strings.TrimPrefix(image.URL, source.Base)
		if release.Link != catalogURL && release.Link != image.URL {
			return nil, errors.New("Fedora discovery returned an unexpected download location")
		}
		size, err := release.Size.Int64()
		if err != nil || size < 17*2048 || size%2048 != 0 || !media.ValidChecksum(release.SHA256) {
			return nil, errors.New("invalid Fedora ISO discovery metadata")
		}
		image.SHA256, image.Bytes = release.SHA256, size
		image.ID = imageID(source.ID, image.Filename, image.SHA256)
		if previous, found := seen[image.Filename]; found {
			if previous != image {
				return nil, errors.New("Fedora discovery returned conflicting ISO metadata")
			}
			continue
		}
		seen[image.Filename] = image
		result = append(result, fedoraEntry{image: image, checksum: checksum})
	}
	if len(result) == 0 {
		return nil, errors.New("Fedora discovery has no supported stable x86_64 installers")
	}
	if len(result) > 24 {
		return nil, errors.New("Fedora discovery returned too many supported installers")
	}
	return result, nil
}

func (s *Service) fetchFedora(ctx context.Context, source definition) ([]Image, error) {
	body, err := metadata(ctx, s.client, source.Index)
	if err != nil {
		return nil, err
	}
	entries, err := fedoraEntries(source, body, time.Now())
	if err != nil {
		return nil, err
	}
	verified := make(map[string]map[string]isoChecksum)
	var images []Image
	for _, entry := range entries {
		manifest, found := verified[entry.checksum]
		if !found {
			raw, err := metadata(ctx, s.client, entry.checksum)
			if err != nil {
				return nil, err
			}
			plain, err := verifySignedManifest(ctx, s.verifier, source.Family, entry.image.Signer, raw, nil)
			if err != nil {
				return nil, err
			}
			manifest, err = readBSDChecksums(plain, func(name string) bool {
				return fedoraServerISO.MatchString(name) || fedoraLiveISO.MatchString(name)
			})
			if err != nil {
				return nil, err
			}
			verified[entry.checksum] = manifest
		}
		if listed := manifest[entry.image.Filename]; listed.digest != entry.image.SHA256 || listed.bytes != entry.image.Bytes {
			return nil, errors.New("Fedora discovery disagrees with the verified checksum or size")
		}
		images = append(images, entry.image)
	}
	return images, nil
}
