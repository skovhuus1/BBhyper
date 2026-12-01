package update

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
)

const (
	Image         = "BBHyper-amd64.iso"
	Package       = "bbhyper-update-amd64.tar.zst"
	SBOM          = "SBOM.json"
	ManifestFile  = "release-manifest.json"
	SignatureFile = "release-manifest.sig"
)

var (
	revision = regexp.MustCompile(`^[a-f0-9]{40}$`)
	digest   = regexp.MustCompile(`^[a-f0-9]{64}$`)
	version  = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*)?(\+[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*)?$`)
	assets   = []string{Image, Package, SBOM}
)

type Manifest struct {
	Schema       int     `json:"schemaVersion"`
	Product      string  `json:"product"`
	Version      string  `json:"version"`
	Channel      string  `json:"channel"`
	Architecture string  `json:"architecture"`
	Debian       string  `json:"debian"`
	Commit       string  `json:"commit"`
	Artifacts    []Asset `json:"artifacts"`
}

type Asset struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

func CreateManifest(root *os.Root, releaseVersion, channel, commit string) (Manifest, error) {
	m := Manifest{Schema: 1, Product: "BBHyper", Version: releaseVersion, Channel: channel, Architecture: "amd64", Debian: "trixie", Commit: commit}
	if err := m.validateMetadata(); err != nil {
		return Manifest{}, err
	}
	for _, name := range assets {
		asset, err := readAsset(root, name)
		if err != nil {
			return Manifest{}, fmt.Errorf("hash %s: %w", name, err)
		}
		m.Artifacts = append(m.Artifacts, asset)
	}
	return m, nil
}

func (m Manifest) validateMetadata() error {
	parsed, err := parseVersion(m.Version)
	if m.Schema != 1 || m.Product != "BBHyper" || m.Architecture != "amd64" || m.Debian != "trixie" ||
		err != nil || !revision.MatchString(m.Commit) {
		return errors.New("invalid BBHyper release metadata")
	}
	prerelease := len(parsed.prerelease) > 0
	if (m.Channel == "stable" && prerelease) ||
		((m.Channel == "development" || m.Channel == "beta") && !prerelease) ||
		!slices.Contains([]string{"stable", "beta", "development"}, m.Channel) {
		return errors.New("release channel does not match the SemVer version")
	}
	return nil
}

func Parse(payload []byte) (Manifest, error) {
	var m Manifest
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&m); err != nil {
		return Manifest{}, errors.New("invalid release manifest JSON")
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return Manifest{}, errors.New("unexpected data after the release manifest")
	}
	return m, m.validate()
}

func (m Manifest) validate() error {
	if err := m.validateMetadata(); err != nil {
		return err
	}
	if len(m.Artifacts) != len(assets) {
		return errors.New("missing or extra release artifacts")
	}
	for i, asset := range m.Artifacts {
		if asset.Name != assets[i] || asset.Size <= 0 || !digest.MatchString(asset.SHA256) {
			return errors.New("invalid release artifact metadata")
		}
	}
	return nil
}

func VerifyManifest(payload, signature []byte, publicKey ed25519.PublicKey) (Manifest, error) {
	if len(publicKey) != ed25519.PublicKeySize || !ed25519.Verify(publicKey, payload, signature) {
		return Manifest{}, errors.New("release manifest signature is invalid")
	}
	return Parse(payload)
}

func (m Manifest) VerifyArtifacts(root *os.Root) error {
	if err := m.validate(); err != nil {
		return err
	}
	for _, expected := range m.Artifacts {
		if err := verifyAsset(root, expected); err != nil {
			return err
		}
	}
	return nil
}

// VerifyArtifact checks one file named by a verified release manifest.
func (m Manifest) VerifyArtifact(root *os.Root, name string) error {
	if err := m.validate(); err != nil {
		return err
	}
	index := slices.Index(assets, name)
	if index < 0 {
		return errors.New("artifact is not listed in the BBHyper release manifest")
	}
	return verifyAsset(root, m.Artifacts[index])
}

func verifyAsset(root *os.Root, expected Asset) error {
	actual, err := readAsset(root, expected.Name)
	if err != nil {
		return fmt.Errorf("hash %s: %w", expected.Name, err)
	}
	if actual.Size != expected.Size ||
		subtle.ConstantTimeCompare([]byte(actual.SHA256), []byte(expected.SHA256)) != 1 {
		return fmt.Errorf("%s differs from the signed manifest", expected.Name)
	}
	return nil
}

func readAsset(root *os.Root, name string) (Asset, error) {
	file, before, err := openRegular(root, name)
	if err != nil {
		return Asset{}, err
	}
	defer file.Close()
	hash := sha256.New()
	count, err := io.Copy(hash, file)
	if err != nil {
		return Asset{}, err
	}
	after, err := file.Stat()
	if err != nil || count != before.Size() || after.Size() != count || !after.ModTime().Equal(before.ModTime()) {
		return Asset{}, errors.New("release file changed during hashing")
	}
	return Asset{Name: name, Size: count, SHA256: hex.EncodeToString(hash.Sum(nil))}, nil
}

func openRegular(root *os.Root, name string) (*os.File, os.FileInfo, error) {
	before, err := root.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !before.Mode().IsRegular() || before.Size() <= 0 {
		return nil, nil, errors.New("expected a non-empty regular release file")
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(before, info) || info.Size() != before.Size() {
		file.Close()
		return nil, nil, errors.New("release file changed before it could be read")
	}
	return file, info, nil
}
