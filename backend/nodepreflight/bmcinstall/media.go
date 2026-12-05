package bmcinstall

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/url"
	"os"
	"strings"

	update "virtualization-platform/update-engine"
)

var ErrMedia = errors.New("trusted BMC installer media is unavailable")

type Media struct {
	ID                string `json:"id"`
	Version           string `json:"version"`
	SHA256            string `json:"sha256"`
	RegistrationMedia bool   `json:"registrationMedia,omitempty"`
}

type mediaSource struct {
	directory, address, caFile string
}

type signedMedia struct {
	Media
	address           string
	ca, manifest, sig []byte
	key               ed25519.PublicKey
}

func (s *Service) Media() (Media, error) {
	media, err := s.signedMedia()
	return media.Media, err
}

func (s *Service) signedMedia() (signedMedia, error) {
	if s == nil || s.source.directory == "" {
		return signedMedia{}, ErrMedia
	}
	source := s.source
	address, err := url.Parse(source.address)
	if err != nil || address.Scheme != "https" || address.Hostname() == "" || address.Path == "" || address.Path == "/" ||
		address.User != nil || address.RawQuery != "" || address.ForceQuery || strings.Contains(source.address, "#") {
		return signedMedia{}, ErrMedia
	}
	_, keys, err := s.updates.BootstrapTrust()
	if err != nil {
		return signedMedia{}, ErrMedia
	}
	root, err := os.OpenRoot(source.directory)
	if err != nil {
		return signedMedia{}, ErrMedia
	}
	defer root.Close()
	manifest, err := readMetadata(root.Open, update.ManifestFile, 64<<10)
	if err != nil {
		return signedMedia{}, ErrMedia
	}
	wireSignature, err := readMetadata(root.Open, update.SignatureFile, 4<<10)
	if err != nil {
		return signedMedia{}, ErrMedia
	}
	sig, err := update.DecodeSignature(wireSignature)
	if err != nil {
		return signedMedia{}, ErrMedia
	}
	var ca []byte
	if source.caFile != "" {
		ca, err = readMetadata(os.Open, source.caFile, 128<<10)
		if err != nil {
			return signedMedia{}, ErrMedia
		}
	}
	for _, key := range keys {
		release, err := update.VerifyManifest(manifest, sig, key)
		if err != nil {
			continue
		}
		for _, asset := range release.Artifacts {
			if asset.Name == update.Image {
				digest := sha256.Sum256(manifest)
				return signedMedia{Media: Media{ID: hex.EncodeToString(digest[:]), Version: release.Version, SHA256: asset.SHA256,
					RegistrationMedia: s.inventory != nil && update.VersionAtLeast(release.Version, "0.1.0-dev.129")},
					address: source.address, manifest: manifest, sig: sig, key: key, ca: ca}, nil
			}
		}
	}
	return signedMedia{}, ErrMedia
}

func readMetadata(open func(string) (*os.File, error), name string, max int64) ([]byte, error) {
	file, err := open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, ErrMedia
	}
	data, err := io.ReadAll(io.LimitReader(file, max+1))
	if err != nil || len(data) == 0 || int64(len(data)) > max {
		return nil, ErrMedia
	}
	return data, nil
}
