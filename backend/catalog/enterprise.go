package catalog

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

var enterprisePublishers = map[string]struct {
	product     string
	isoPrefix   string
	root        string
	supportPage string
	signature   string
}{
	"almalinux": {
		product:     "AlmaLinux",
		isoPrefix:   "AlmaLinux",
		root:        "https://repo.almalinux.org/almalinux/",
		supportPage: "https://wiki.almalinux.org/release-notes/",
	},
	"rocky": {
		product:     "Rocky Linux",
		isoPrefix:   "Rocky",
		root:        "https://dl.rockylinux.org/pub/rocky/",
		supportPage: "https://docs.rockylinux.org/releases/",
		signature:   "CHECKSUM.asc",
	},
}

var enterpriseISO = regexp.MustCompile(`^(AlmaLinux|Rocky)-([1-9][0-9]?\.[0-9]+)(?:-([0-9]{8}\.[0-9]+))?-(x86_64(?:_v2)?)-(boot|minimal|dvd1?)\.iso$`)

func isEnterpriseLinux(family string) bool {
	_, supported := enterprisePublishers[family]
	return supported
}

func validateEnterpriseSource(source definition) error {
	publisher := enterprisePublishers[source.Family]
	id := source.Family + "-" + source.Series
	switch source.RepositoryArch {
	case "x86_64":
	case "x86_64_v2":
		if source.Family != "almalinux" || source.Series != "10" {
			return fmt.Errorf("unsupported repository architecture for %q", source.ID)
		}
		id += "-v2"
	default:
		return fmt.Errorf("unsupported repository architecture for %q", source.ID)
	}
	active, activeErr := time.Parse(time.DateOnly, source.StandardUntil)
	eol, eolErr := time.Parse(time.DateOnly, source.EndOfLife)
	if source.ID != id || !enterpriseSeries.MatchString(source.Series) ||
		source.Base != publisher.root+source.Series+"/isos/"+source.RepositoryArch+"/" ||
		source.Signature != publisher.signature || source.SupportPage != publisher.supportPage ||
		!publisherFingerprint.MatchString(source.Fingerprint) || activeErr != nil || eolErr != nil || !eol.After(active) ||
		source.LTS || source.Index != "" || len(source.Releases) != 0 {
		return fmt.Errorf("invalid enterprise catalog definition %q", source.ID)
	}
	if _, err := assets.ReadFile("trust/" + source.Family + ".gpg"); err != nil {
		return err
	}
	return nil
}

var enterpriseSeries = regexp.MustCompile(`^[1-9][0-9]?$`)

func enterpriseImage(source definition, filename string) (Image, string, bool) {
	publisher := enterprisePublishers[source.Family]
	match := enterpriseISO.FindStringSubmatch(filename)
	if match == nil || match[4] != source.RepositoryArch || !matchesSeries(source.Series, match[2]) ||
		match[1] != publisher.isoPrefix {
		return Image{}, "", false
	}
	format := match[5]
	switch format {
	case "boot":
		format = "netinst"
	case "dvd1":
		format = "dvd"
	}
	var cpuProfile string
	switch {
	case source.Series == "10" && source.RepositoryArch == "x86_64":
		cpuProfile = "x86-64-v3"
	case source.RepositoryArch == "x86_64_v2" || source.Family == "rocky" && source.Series == "9":
		cpuProfile = "x86-64-v2"
	}
	return Image{
		SourceID: source.ID, Product: publisher.product, Family: source.Family,
		Series: source.Series, Version: match[2], Architecture: "amd64", CPUProfile: cpuProfile,
		Filename: filename, URL: source.Base + filename, Signer: source.Fingerprint,
		StandardUntil: source.StandardUntil, EndOfLife: source.EndOfLife, SupportPage: source.SupportPage,
		Unattended: "Kickstart", Format: format, Resources: Resources{2, 2048, 24},
	}, match[3], true
}

func enterpriseCandidates(source definition, manifest []byte) ([]Image, error) {
	checksums, err := readBSDChecksums(manifest, func(name string) bool {
		_, _, ok := enterpriseImage(source, name)
		return ok
	})
	if err != nil {
		return nil, err
	}
	type installer struct {
		image Image
		build string
	}
	var installers []installer
	for name, record := range checksums {
		if record.digest == "" {
			continue
		}
		image, build, _ := enterpriseImage(source, name)
		image.SHA256, image.Bytes = record.digest, record.bytes
		image.ID = imageID(source.ID, name, record.digest)
		installers = append(installers, installer{image, build})
	}
	if len(installers) == 0 {
		return nil, errors.New("the signed catalog has no supported installation images")
	}
	slices.SortFunc(installers, func(a, b installer) int {
		if versions := compareVersion(b.image.Version, a.image.Version); versions != 0 {
			return versions
		}
		if formats := strings.Compare(a.image.Format, b.image.Format); formats != 0 {
			return formats
		}
		if builds := compareVersion(b.build, a.build); builds != 0 {
			return builds
		}
		return strings.Compare(a.image.Filename, b.image.Filename)
	})
	latest := installers[0].image.Version
	lastFormat := ""
	var images []Image
	for _, entry := range installers {
		if entry.image.Version != latest {
			break
		}
		if entry.image.Format != lastFormat {
			images = append(images, entry.image)
			lastFormat = entry.image.Format
		}
	}
	return images, nil
}

func (s *Service) fetchEnterprise(ctx context.Context, source definition) ([]Image, error) {
	manifest, err := metadata(ctx, s.client, source.Base+"CHECKSUM")
	if err != nil {
		return nil, err
	}
	var signature []byte
	if source.Signature != "" {
		signature, err = metadata(ctx, s.client, source.Base+source.Signature)
		if err != nil {
			return nil, err
		}
	}
	plaintext, err := verifySignedManifest(ctx, s.verifier, source.Family, source.Fingerprint, manifest, signature)
	if err != nil {
		return nil, err
	}
	return enterpriseCandidates(source, plaintext)
}
