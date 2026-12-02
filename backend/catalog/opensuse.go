package catalog

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"virtualization-platform/backend/media"
)

const (
	suseMetadata   = "https://download.opensuse.org/"
	suseContent    = "https://downloadcontent.opensuse.org/"
	suseTumbleweed = "tumbleweed"
)

var (
	suseLeapSeries    = regexp.MustCompile(`^16\.[0-9]+$`)
	suseLeapISO       = regexp.MustCompile(`^Leap-(16\.[0-9]+)-(offline|online)-installer-x86_64-Build([0-9]+\.[0-9]+)\.install\.iso$`)
	suseTumbleweedISO = regexp.MustCompile(`^openSUSE-Tumbleweed-(DVD|NET|GNOME-Live|KDE-Live|XFCE-Live|Rescue-CD)-x86_64-Snapshot([0-9]{8})-Media\.iso$`)
	suseLink          = regexp.MustCompile(`(?i)\bhref\s*=\s*["'](?:\./)?([a-z0-9._-]+)["']`)
)

func validateSUSESource(source definition) error {
	base, support := suseMetadata+"tumbleweed/iso/", "https://get.opensuse.org/tumbleweed/"
	if source.Series == suseTumbleweed {
		if source.StandardUntil != "" {
			return fmt.Errorf("rolling source %q must have no fixed end date", source.ID)
		}
	} else {
		base = suseMetadata + "distribution/leap/" + source.Series + "/offline/"
		support = "https://get.opensuse.org/leap/" + source.Series + "/"
		if _, err := time.Parse("2006-01", source.StandardUntil); !suseLeapSeries.MatchString(source.Series) || err != nil {
			return fmt.Errorf("invalid openSUSE Leap release %q", source.ID)
		}
	}
	if source.ID != "opensuse-"+source.Series || source.Base != base || source.SupportPage != support ||
		source.Signature != ".asc" || !publisherFingerprint.MatchString(source.Fingerprint) ||
		source.LTS || source.EndOfLife != "" || source.Index != "" || source.RepositoryArch != "" || len(source.Releases) != 0 {
		return fmt.Errorf("invalid openSUSE catalog definition %q", source.ID)
	}
	_, err := assets.ReadFile("trust/opensuse.gpg")
	return err
}

func suseImage(source definition, filename string) (build string, image Image, ok bool) {
	image = Image{
		SourceID: source.ID, Family: source.Family, Series: source.Series, Architecture: "amd64",
		Filename: filename, URL: suseContent + strings.TrimPrefix(source.Base, suseMetadata) + filename,
		Signer: source.Fingerprint, StandardUntil: source.StandardUntil, SupportPage: source.SupportPage,
		Resources: Resources{2, 4096, 32},
	}
	if source.Series == suseTumbleweed {
		match := suseTumbleweedISO.FindStringSubmatch(filename)
		if match == nil {
			return "", Image{}, false
		}
		if _, err := time.Parse("20060102", match[2]); err != nil {
			return "", Image{}, false
		}
		image.Product, image.Version, image.Rolling = "openSUSE Tumbleweed", match[2], true
		switch match[1] {
		case "DVD":
			image.Format, image.Unattended = "dvd", "AutoYaST"
		case "NET":
			image.Format, image.Unattended = "netinst", "AutoYaST"
		case "Rescue-CD":
			image.Format, image.Resources = "rescue", Resources{2, 2048, 8}
		default:
			image.Format = strings.ToLower(match[1])
		}
		return match[2], image, true
	}
	match := suseLeapISO.FindStringSubmatch(filename)
	if match == nil || match[1] != source.Series {
		return "", Image{}, false
	}
	image.Product, image.Version, image.CPUProfile, image.Unattended = "openSUSE Leap", match[1], "x86-64-v2", "Agama"
	image.Format = "offline"
	if match[2] == "online" {
		image.Format = "netinst"
	}
	return match[3], image, true
}

func suseCandidates(source definition, index []byte, extension string) []Image {
	files := make(map[string]bool)
	for _, entry := range suseLink.FindAllSubmatch(index, -1) {
		files[string(entry[1])] = true
	}
	type candidate struct {
		image Image
		build string
	}
	latest := make(map[string]candidate)
	for name := range files {
		build, image, ok := suseImage(source, name)
		if !ok || !files[name+extension] || !files[name+extension+source.Signature] {
			continue
		}
		previous, exists := latest[image.Format]
		if !exists || compareVersion(build, previous.build) > 0 {
			latest[image.Format] = candidate{image, build}
		}
	}
	images := make([]Image, 0, len(latest))
	for _, entry := range latest {
		images = append(images, entry.image)
	}
	slices.SortFunc(images, func(a, b Image) int { return strings.Compare(a.Format, b.Format) })
	return images
}

func (s *Service) fetchSUSE(ctx context.Context, source definition) ([]Image, error) {
	index, err := metadata(ctx, s.client, source.Base)
	if err != nil {
		return nil, err
	}
	extension := ".sha512"
	if source.Series == suseTumbleweed {
		extension = ".sha256"
	}
	images := suseCandidates(source, index, extension)
	if len(images) == 0 {
		return nil, errors.New("the openSUSE index contains no supported ISO with a checksum signature")
	}
	var workers sync.WaitGroup
	failures := make([]error, len(images))
	for i := range images {
		workers.Go(func() { failures[i] = s.verifySUSEImage(ctx, source, &images[i], extension) })
	}
	workers.Wait()
	return images, errors.Join(failures...)
}

func (s *Service) verifySUSEImage(ctx context.Context, source definition, image *Image, extension string) error {
	path := source.Base + image.Filename
	manifest, err := metadata(ctx, s.client, path+extension)
	if err != nil {
		return err
	}
	signature, err := metadata(ctx, s.client, path+extension+source.Signature)
	if err != nil {
		return err
	}
	plaintext, err := verifySignedManifest(ctx, s.verifier, source.Family, source.Fingerprint, manifest, signature)
	if err != nil {
		return err
	}
	fields := strings.Fields(string(plaintext))
	if len(fields) != 2 || strings.TrimPrefix(fields[1], "*") != image.Filename {
		return errors.New("signed openSUSE checksum does not identify the selected ISO")
	}
	sum := strings.ToLower(fields[0])
	if extension == ".sha256" {
		if !media.ValidChecksum(sum) {
			return errors.New("invalid signed openSUSE SHA-256")
		}
		image.SHA256 = sum
	} else {
		if !media.ValidSHA512(sum) {
			return errors.New("invalid signed openSUSE SHA-512")
		}
		metalink, err := metadata(ctx, s.client, path+".meta4")
		if err != nil {
			return err
		}
		if err := bindSUSEMetalink(image, sum, metalink); err != nil {
			return err
		}
	}
	image.ID = image.catalogID()
	return nil
}

func bindSUSEMetalink(image *Image, signedSHA512 string, body []byte) error {
	var metalink struct {
		XMLName xml.Name `xml:"urn:ietf:params:xml:ns:metalink metalink"`
		Files   []struct {
			Name   string `xml:"name,attr"`
			Size   int64  `xml:"size"`
			Hashes []struct {
				Algorithm string `xml:"type,attr"`
				Digest    string `xml:",chardata"`
			} `xml:"hash"`
		} `xml:"file"`
	}
	if err := xml.Unmarshal(body, &metalink); err != nil || len(metalink.Files) != 1 || metalink.Files[0].Name != image.Filename {
		return errors.New("invalid openSUSE Metalink for the selected ISO")
	}
	file := metalink.Files[0]
	if file.Size < 17*2048 || file.Size%2048 != 0 {
		return errors.New("invalid openSUSE Metalink ISO size")
	}
	checksums := make(map[string]string)
	for _, hash := range file.Hashes {
		if hash.Algorithm == "sha-256" || hash.Algorithm == "sha-512" {
			if _, found := checksums[hash.Algorithm]; found {
				return errors.New("duplicate openSUSE Metalink checksum")
			}
			checksums[hash.Algorithm] = strings.ToLower(strings.TrimSpace(hash.Digest))
		}
	}
	if !media.ValidChecksum(checksums["sha-256"]) || checksums["sha-512"] != signedSHA512 {
		return errors.New("openSUSE Metalink does not match the signed SHA-512")
	}
	// The node verifies both digests. SHA-256 remains the local media identity.
	image.SHA256, image.SHA512, image.Bytes = checksums["sha-256"], signedSHA512, file.Size
	return nil
}
