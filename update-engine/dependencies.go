package update

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const DependenciesManifestFile = "node-dependencies.json"
const DependenciesSignatureFile = "node-dependencies.sig"
const maxDependenciesManifest = 2 << 20
const maxDependenciesIndex = 32 << 20
const maxDependenciesBytes = 8 << 30

type DependenciesManifest struct {
	Schema       int      `json:"schemaVersion"`
	Product      string   `json:"product"`
	Kind         string   `json:"kind"`
	Architecture string   `json:"architecture"`
	Debian       string   `json:"debian"`
	Packages     []string `json:"packages"`
	Index        Asset    `json:"index"`
	Archives     []Asset  `json:"archives"`
}

type DependencyInstallation struct {
	ManifestID string            `json:"manifestId"`
	Packages   []string          `json:"packages"`
	Simulated  bool              `json:"simulated"`
	Resumed    bool              `json:"resumed"`
	Kernel     *DependencyKernel `json:"kernel,omitempty"`
}

const DebianKernelPackage = "linux-image-amd64"

var kernelRelease = regexp.MustCompile(`^[0-9][0-9A-Za-z.+_-]{0,126}$`)

type DependencyKernel struct {
	Running        string `json:"running"`
	Installed      string `json:"installed"`
	RebootRequired bool   `json:"rebootRequired"`
}

func (k DependencyKernel) Valid() bool {
	return kernelRelease.MatchString(k.Running) && kernelRelease.MatchString(k.Installed) &&
		strings.HasSuffix(k.Installed, "-amd64") && k.RebootRequired == (k.Running != k.Installed)
}

var debPackage = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]{1,127}$`)

func CreateDependenciesManifest(root *os.Root, packages []string) (DependenciesManifest, error) {
	packages = slices.Clone(packages)
	slices.Sort(packages)
	m := DependenciesManifest{Schema: 1, Product: "BBHyper", Kind: "node-dependencies", Architecture: "amd64", Debian: "trixie", Packages: packages}
	var err error
	m.Index, err = readAsset(root, "Packages")
	if err != nil {
		return DependenciesManifest{}, err
	}
	entries, err := fs.ReadDir(root.FS(), "pool")
	if err != nil {
		return DependenciesManifest{}, err
	}
	for _, entry := range entries {
		item, err := readAsset(root, "pool/"+entry.Name())
		if err != nil {
			return DependenciesManifest{}, err
		}
		m.Archives = append(m.Archives, item)
	}
	if err := m.validate(); err != nil {
		return DependenciesManifest{}, err
	}
	return m, m.validateIndex(root)
}

func ParseDependenciesManifest(data []byte) (DependenciesManifest, error) {
	var m DependenciesManifest
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if len(data) > maxDependenciesManifest || decoder.Decode(&m) != nil || !errors.Is(decoder.Decode(new(json.RawMessage)), io.EOF) {
		return DependenciesManifest{}, errors.New("invalid node dependency manifest JSON")
	}
	return m, m.validate()
}

func (m DependenciesManifest) validate() error {
	if m.Schema != 1 || m.Product != "BBHyper" || m.Kind != "node-dependencies" || m.Architecture != "amd64" || m.Debian != "trixie" ||
		len(m.Packages) == 0 || len(m.Packages) > 256 || len(m.Archives) == 0 || len(m.Archives) > 4096 ||
		m.Index.Name != "Packages" || !ValidID(m.Index.SHA256) || m.Index.Size <= 0 || m.Index.Size > maxDependenciesIndex {
		return errors.New("invalid Debian dependency metadata")
	}
	for i, pkg := range m.Packages {
		if !debPackage.MatchString(pkg) || (i > 0 && m.Packages[i-1] >= pkg) {
			return errors.New("dependency targets must be sorted unique Debian package names")
		}
	}
	total := m.Index.Size
	for i, asset := range m.Archives {
		if !ValidID(asset.SHA256) || asset.Name != "pool/"+asset.SHA256+".deb" || asset.Size <= 0 || asset.Size > maxDependenciesBytes-total ||
			(i > 0 && m.Archives[i-1].Name >= asset.Name) {
			return errors.New("invalid, duplicate or unbounded Debian archive")
		}
		total += asset.Size
	}
	return nil
}

func (m DependenciesManifest) validateIndex(root *os.Root) error {
	data, err := readMetadata(root, m.Index.Name, maxDependenciesIndex)
	if err != nil {
		return err
	}
	index := make(map[string]Asset, len(m.Archives))
	for _, asset := range m.Archives {
		index[asset.Name] = asset
	}
	packages := make(map[string]bool)
	for record := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n\n") {
		fields := map[string]string{}
		for line := range strings.SplitSeq(record, "\n") {
			name, value, found := strings.Cut(line, ":")
			switch name {
			case "Package", "Architecture", "Filename", "Size", "SHA256":
				if !found || fields[name] != "" {
					return errors.New("invalid repeated Debian package control field")
				}
				fields[name] = strings.TrimSpace(value)
			}
		}
		filename := strings.TrimPrefix(fields["Filename"], "./")
		asset, listed := index[filename]
		if !listed || fields["Size"] != strconv.FormatInt(asset.Size, 10) || fields["SHA256"] != asset.SHA256 ||
			(fields["Architecture"] != "amd64" && fields["Architecture"] != "all") || !debPackage.MatchString(fields["Package"]) {
			return errors.New("Debian package index differs from the signed archive list")
		}
		delete(index, filename)
		packages[fields["Package"]] = true
	}
	if len(index) != 0 {
		return errors.New("Debian package index omits signed archives")
	}
	for _, name := range m.Packages {
		if !packages[name] {
			return fmt.Errorf("Debian package index omits requested package %q", name)
		}
	}
	return nil
}

func VerifyDependencies(root *os.Root, keys []ed25519.PublicKey, expected string) (DependenciesManifest, string, error) {
	payload, err := readMetadata(root, DependenciesManifestFile, maxDependenciesManifest)
	if err != nil {
		return DependenciesManifest{}, "", err
	}
	encoded, err := readMetadata(root, DependenciesSignatureFile, maxSignatureSize)
	if err != nil {
		return DependenciesManifest{}, "", err
	}
	return verifyDependencyManifest(payload, encoded, keys, expected)
}

func verifyDependencyManifest(payload, encoded []byte, keys []ed25519.PublicKey, expected string) (DependenciesManifest, string, error) {
	sum := sha256.Sum256(payload)
	id := hex.EncodeToString(sum[:])
	if expected != "" && expected != id {
		return DependenciesManifest{}, "", errors.New("dependency manifest differs from the approved identifier")
	}
	signature, err := DecodeSignature(encoded)
	if err != nil {
		return DependenciesManifest{}, "", err
	}
	for _, key := range keys {
		if len(key) == ed25519.PublicKeySize && ed25519.Verify(key, payload, signature) {
			manifest, err := ParseDependenciesManifest(payload)
			return manifest, id, err
		}
	}
	return DependenciesManifest{}, "", errors.New("dependency manifest is not signed by a trusted key")
}

func SnapshotDependencies(ctx context.Context, source, target *os.Root, manifest DependenciesManifest) error {
	if err := manifest.validate(); err != nil {
		return err
	}
	if err := target.Mkdir("pool", 0700); err != nil {
		return err
	}
	assets := append([]Asset{manifest.Index}, manifest.Archives...)
	for _, asset := range assets {
		if err := snapshotDependencyAsset(ctx, source, target, asset); err != nil {
			return fmt.Errorf("verify dependency asset %q: %w", asset.Name, err)
		}
	}
	return manifest.validateIndex(target)
}

func snapshotDependencyAsset(ctx context.Context, source, target *os.Root, asset Asset) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	input, info, err := openRegular(source, asset.Name)
	if err != nil {
		return err
	}
	defer input.Close()
	if info.Size() != asset.Size {
		return errors.New("asset differs from the signed size")
	}
	hash := sha256.New()
	reader := &io.LimitedReader{R: contextReader{ctx: ctx, reader: input}, N: asset.Size + 1}
	if err := writeSyncedFile(target, asset.Name, io.TeeReader(reader, hash)); err != nil {
		return err
	}
	if reader.N != 1 || hex.EncodeToString(hash.Sum(nil)) != asset.SHA256 {
		return errors.New("asset differs from the signed checksum")
	}
	return nil
}

func ReadDependencyTargets(input io.Reader) ([]string, error) {
	scan := bufio.NewScanner(input)
	var values []string
	for scan.Scan() {
		name := strings.TrimSpace(scan.Text())
		if name == "" || strings.HasPrefix(name, "#") {
			continue
		}
		if len(values) >= 256 || !debPackage.MatchString(name) || slices.Contains(values, name) {
			return nil, errors.New("invalid or duplicate Debian package target")
		}
		values = append(values, name)
	}
	return values, scan.Err()
}
