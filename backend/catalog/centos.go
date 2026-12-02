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

const centOSSupportPage = "https://www.centos.org/download/"

var centOSISO = regexp.MustCompile(`^CentOS-Stream-([1-9][0-9]?)-([0-9]{8}\.[0-9]+)-x86_64-(boot|dvd1)\.iso$`)

func validateCentOSSource(source definition) error {
	_, err := time.Parse(time.DateOnly, source.EndOfLife)
	base := "https://mirror.stream.centos.org/" + source.Series + "-stream/BaseOS/x86_64/iso/"
	if source.ID != "centos-"+source.Series || !enterpriseSeries.MatchString(source.Series) || source.Base != base ||
		source.SupportPage != centOSSupportPage || err != nil || source.EndOfLife != source.StandardUntil ||
		source.Signature != "" || source.Fingerprint != "" || source.RepositoryArch != "" || source.LTS || source.Index != "" || len(source.Releases) != 0 {
		return fmt.Errorf("invalid CentOS Stream catalog definition %q", source.ID)
	}
	return nil
}

func centOSImage(source definition, filename string) (Image, bool) {
	match := centOSISO.FindStringSubmatch(filename)
	if match == nil || match[1] != source.Series {
		return Image{}, false
	}
	if _, err := time.Parse("20060102", strings.SplitN(match[2], ".", 2)[0]); err != nil {
		return Image{}, false
	}
	format := "dvd"
	if match[3] == "boot" {
		format = "netinst"
	}
	var cpuProfile string
	switch source.Series {
	case "9":
		cpuProfile = "x86-64-v2"
	case "10":
		cpuProfile = "x86-64-v3"
	}
	return Image{
		SourceID: source.ID, Product: "CentOS Stream", Family: source.Family, Series: source.Series,
		Version: source.Series + "." + match[2], Format: format, Architecture: "amd64", CPUProfile: cpuProfile,
		Filename: filename, URL: source.Base + filename, StandardUntil: source.StandardUntil, EndOfLife: source.EndOfLife,
		SupportPage: source.SupportPage, Unattended: "Kickstart", Resources: Resources{2, 2048, 24},
	}, true
}

func (s *Service) fetchCentOS(ctx context.Context, source definition) ([]Image, error) {
	// CentOS publishes these checksums directly over HTTPS without an ISO checksum signature.
	manifest, err := metadata(ctx, s.client, source.Base+"SHA256SUM")
	if err != nil {
		return nil, err
	}
	checksums, err := readBSDChecksums(manifest, func(name string) bool {
		_, ok := centOSImage(source, name)
		return ok
	})
	if err != nil {
		return nil, err
	}
	latest := make(map[string]Image)
	for name, record := range checksums {
		if record.digest == "" {
			continue
		}
		image, _ := centOSImage(source, name)
		if compareVersion(image.Version, latest[image.Format].Version) > 0 {
			image.SHA256, image.Bytes = record.digest, record.bytes
			image.ID = image.catalogID()
			latest[image.Format] = image
		}
	}
	if len(latest) == 0 {
		return nil, errors.New("the CentOS Stream checksum index contains no supported ISO")
	}
	images := make([]Image, 0, len(latest))
	for _, image := range latest {
		images = append(images, image)
	}
	slices.SortFunc(images, func(a, b Image) int { return strings.Compare(a.Format, b.Format) })
	return images, nil
}
