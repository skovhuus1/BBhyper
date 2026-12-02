package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"virtualization-platform/backend/media"
)

const (
	archIndex   = "https://archlinux.org/releng/releases/json/"
	archMirror  = "https://geo.mirror.pkgbuild.com/iso/"
	archSupport = "https://archlinux.org/download/"
)

var archISO = regexp.MustCompile(`^archlinux-([0-9]{4}\.[0-9]{2}\.[0-9]{2})-x86_64\.iso$`)

func validateArchSource(source definition) error {
	if source.ID != "archlinux-rolling" || source.Series != "rolling" || source.Base != archMirror ||
		source.Index != archIndex || source.SupportPage != archSupport || source.Signature != ".sig" ||
		source.Fingerprint != media.ArchISOSigner || source.StandardUntil != "" || source.EndOfLife != "" ||
		source.RepositoryArch != "" || source.LTS || len(source.Releases) != 0 {
		return fmt.Errorf("invalid Arch Linux catalog definition %q", source.ID)
	}
	return nil
}

func archImage(source definition, filename string) (Image, bool) {
	match := archISO.FindStringSubmatch(filename)
	if match == nil {
		return Image{}, false
	}
	if _, err := time.Parse("2006.01.02", match[1]); err != nil {
		return Image{}, false
	}
	return Image{
		SourceID: source.ID, Product: "Arch Linux", Family: source.Family, Series: source.Series, Version: match[1],
		Architecture: "amd64", Filename: filename, URL: source.Base + match[1] + "/" + filename, Signer: source.Fingerprint,
		SignatureOnHost: true, Rolling: true, Format: "live", SupportPage: source.SupportPage,
		Unattended: "archinstall", Resources: Resources{2, 2048, 24},
	}, true
}

func latestArchImage(source definition, feed []byte, now time.Time) (Image, error) {
	var index struct {
		Version  int `json:"version"`
		Releases []struct {
			Version     string `json:"version"`
			ReleaseDate string `json:"release_date"`
			Available   bool   `json:"available"`
			Path        string `json:"iso_url"`
			SHA256      string `json:"sha256_sum"`
			Signer      string `json:"pgp_fingerprint"`
			Torrent     struct {
				Name   string `json:"file_name"`
				Length int64  `json:"file_length"`
			} `json:"torrent"`
		} `json:"releases"`
	}
	if err := json.Unmarshal(feed, &index); err != nil || index.Version != 1 {
		return Image{}, errors.New("invalid Arch Linux release index")
	}
	latest := -1
	for i, release := range index.Releases {
		date, err := time.Parse("2006.01.02", release.Version)
		if !release.Available || err != nil || date.After(now.UTC()) || date.Format(time.DateOnly) != release.ReleaseDate {
			continue
		}
		if latest < 0 || release.Version > index.Releases[latest].Version {
			latest = i
		}
	}
	if latest < 0 {
		return Image{}, errors.New("the Arch Linux release index contains no available release")
	}
	release := index.Releases[latest]
	name := "archlinux-" + release.Version + "-x86_64.iso"
	image, ok := archImage(source, name)
	if !ok || release.Path != "/iso/"+release.Version+"/"+name || release.Signer != source.Fingerprint ||
		release.Torrent.Name != name || release.Torrent.Length < 17*2048 || release.Torrent.Length%2048 != 0 ||
		!media.ValidChecksum(release.SHA256) {
		return Image{}, errors.New("invalid or untrusted metadata for the latest Arch Linux ISO")
	}
	image.SHA256, image.Bytes = release.SHA256, release.Torrent.Length
	return image, nil
}

func (s *Service) fetchArch(ctx context.Context, source definition) ([]Image, error) {
	feed, err := metadata(ctx, s.client, source.Index)
	if err != nil {
		return nil, err
	}
	image, err := latestArchImage(source, feed, time.Now())
	if err != nil {
		return nil, err
	}
	signature, err := metadata(ctx, s.client, image.URL+source.Signature)
	if err != nil {
		return nil, err
	}
	image.Signature = &media.PublisherSignature{Fingerprint: source.Fingerprint, OpenPGP: signature}
	if !image.Signature.Valid() {
		return nil, errors.New("invalid Arch Linux ISO signature encoding")
	}
	image.ID = image.catalogID()
	return []Image{image}, nil
}
