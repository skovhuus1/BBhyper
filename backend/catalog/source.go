package catalog

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"virtualization-platform/backend/media"
)

//go:embed sources.json trust/*.gpg
var assets embed.FS

type definition struct {
	ID             string                      `json:"id"`
	Family         string                      `json:"family"`
	Series         string                      `json:"series"`
	Base           string                      `json:"base"`
	Signature      string                      `json:"signature"`
	StandardUntil  string                      `json:"standardUntil"`
	SupportPage    string                      `json:"supportPage"`
	LTS            bool                        `json:"lts"`
	Index          string                      `json:"index,omitempty"`
	Releases       map[string]publisherRelease `json:"releases,omitempty"`
	Fingerprint    string                      `json:"fingerprint,omitempty"`
	RepositoryArch string                      `json:"repositoryArch,omitempty"`
	EndOfLife      string                      `json:"endOfLife,omitempty"`
}

type publisherRelease struct {
	Fingerprint  string `json:"fingerprint"`
	SupportUntil string `json:"supportUntil,omitempty"`
}

type Resources struct {
	VCPUs     int `json:"vcpus"`
	MemoryMiB int `json:"memoryMiB"`
	DiskGiB   int `json:"diskGiB"`
}

type Image struct {
	ID              string                    `json:"id"`
	SourceID        string                    `json:"sourceId"`
	Product         string                    `json:"product"`
	Family          string                    `json:"family"`
	Series          string                    `json:"series"`
	Version         string                    `json:"version"`
	Architecture    string                    `json:"architecture"`
	CPUProfile      string                    `json:"cpuProfile,omitempty"`
	Filename        string                    `json:"filename"`
	URL             string                    `json:"url"`
	SHA256          string                    `json:"sha256"`
	SHA512          string                    `json:"sha512,omitempty"`
	Signer          string                    `json:"signer"`
	Signature       *media.PublisherSignature `json:"publisherSignature,omitempty"`
	SignatureOnHost bool                      `json:"signatureOnHost,omitempty"`
	Bytes           int64                     `json:"bytes,omitempty"`
	LTS             bool                      `json:"lts"`
	StandardUntil   string                    `json:"standardUntil"`
	EndOfLife       string                    `json:"endOfLife,omitempty"`
	SupportPage     string                    `json:"supportPage"`
	SupportScope    string                    `json:"supportScope,omitempty"`
	Unattended      string                    `json:"unattended,omitempty"`
	Format          string                    `json:"format,omitempty"`
	Rolling         bool                      `json:"rolling,omitempty"`
	Resources       Resources                 `json:"resources"`
	Windows         *WindowsOffer             `json:"windows,omitempty"`
}

const (
	ubuntuSigner = "843938DF228D22F7B3742BC0D94AA3F0EFE21092"
	debianSigner = "DF9B9C49EAA9298432589D76DA87E80D6294BE9B"
)

var (
	publisherFingerprint = regexp.MustCompile(`^[A-F0-9]{40}$`)
	ubuntuName           = regexp.MustCompile(`^ubuntu-([0-9]+(?:\.[0-9]+){1,3})-(desktop|live-server)-amd64\.iso$`)
	debianName           = regexp.MustCompile(`^debian-([0-9]+(?:\.[0-9]+){1,3})-amd64-netinst\.iso$`)
)

func sourceDefinitions() ([]definition, error) {
	raw, err := assets.ReadFile("sources.json")
	if err != nil {
		return nil, err
	}
	var definitions []definition
	if err := json.Unmarshal(raw, &definitions); err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(definitions))
	for _, source := range definitions {
		if seen[source.ID] {
			return nil, fmt.Errorf("duplicate catalog definition %q", source.ID)
		}
		seen[source.ID] = true
		switch source.Family {
		case "windows":
			if err := validateWindowsSource(source); err != nil {
				return nil, err
			}
			continue
		case "archlinux":
			if err := validateArchSource(source); err != nil {
				return nil, err
			}
			continue
		case "freebsd":
			if err := validateFreeBSDSource(source); err != nil {
				return nil, err
			}
			continue
		case "linuxmint":
			if err := validateMintSource(source); err != nil {
				return nil, err
			}
			continue
		case "alpine":
			if err := validateAlpineSource(source); err != nil {
				return nil, err
			}
			continue
		case "centos":
			if err := validateCentOSSource(source); err != nil {
				return nil, err
			}
			continue
		case "opensuse":
			if err := validateSUSESource(source); err != nil {
				return nil, err
			}
			continue
		}
		if source.Family == "fedora" {
			if err := validateFedoraSource(source); err != nil {
				return nil, err
			}
			continue
		}
		if isEnterpriseLinux(source.Family) {
			if err := validateEnterpriseSource(source); err != nil {
				return nil, err
			}
			continue
		}
		base, err := url.Parse(source.Base)
		expectedHost, expectedSignature := "releases.ubuntu.com", "SHA256SUMS.gpg"
		switch source.Family {
		case "ubuntu":
		case "debian":
			expectedHost, expectedSignature = "cdimage.debian.org", "SHA256SUMS.sign"
		default:
			return nil, fmt.Errorf("unknown catalog publisher %q", source.Family)
		}
		_, dateErr := time.Parse("2006-01", source.StandardUntil)
		if err != nil || base.Scheme != "https" || base.Host != expectedHost || base.User != nil ||
			base.RawQuery != "" || base.Fragment != "" || !strings.HasSuffix(base.Path, "/") ||
			source.ID != source.Family+"-"+source.Series || source.Series == "" ||
			source.Signature != expectedSignature || source.Index != "" || len(source.Releases) != 0 ||
			source.Fingerprint != "" || source.RepositoryArch != "" || source.EndOfLife != "" || dateErr != nil {
			return nil, fmt.Errorf("invalid catalog definition %q", source.ID)
		}
	}
	return definitions, nil
}

func candidates(source definition, manifest []byte) ([]Image, error) {
	discovered := []Image{}
	seen := map[string]string{}
	scanner := bufio.NewScanner(bytes.NewReader(manifest))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) != 2 {
			continue
		}
		digest := strings.ToLower(fields[0])
		name := strings.TrimPrefix(fields[1], "*")
		image, matched := identify(source, name)
		if !matched {
			continue
		}
		if !media.ValidChecksum(digest) {
			return nil, errors.New("invalid hash for a supported installation image")
		}
		if previous, found := seen[name]; found {
			if previous != digest {
				return nil, errors.New("conflicting hashes for a supported installation image")
			}
			continue
		}
		seen[name] = digest
		image.SHA256 = digest
		image.ID = imageID(source.ID, name, digest)
		discovered = append(discovered, image)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(discovered) == 0 {
		return nil, errors.New("the signed catalog has no supported installation images")
	}
	slices.SortFunc(discovered, func(a, b Image) int {
		if n := strings.Compare(a.Product, b.Product); n != 0 {
			return n
		}
		return compareVersion(b.Version, a.Version)
	})
	return discovered, nil
}

func imageID(sourceID, filename, digest string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(sourceID+"\n"+filename+"\n"+digest)))
}

func (i Image) catalogID() string {
	digest := i.SHA256
	if i.SHA512 != "" {
		digest += "\n" + i.SHA512
	}
	if i.Signature != nil {
		digest += fmt.Sprintf("\n%x", sha256.Sum256(i.Signature.OpenPGP))
	}
	return imageID(i.SourceID, i.Filename, digest)
}

func signingKey(source definition) string {
	if source.Family == "debian" {
		return debianSigner
	}
	return ubuntuSigner
}

func identify(source definition, filename string) (Image, bool) {
	switch source.Family {
	case "archlinux":
		return archImage(source, filename)
	case "freebsd":
		return freeBSDImage(source, filename)
	case "linuxmint":
		return mintImage(source, filename)
	case "alpine":
		return alpineImage(source, filename)
	case "centos":
		return centOSImage(source, filename)
	case "opensuse":
		_, image, ok := suseImage(source, filename)
		return image, ok
	}
	if source.Family == "fedora" {
		image, _, ok := fedoraImage(source, filename)
		return image, ok
	}
	if isEnterpriseLinux(source.Family) {
		image, _, ok := enterpriseImage(source, filename)
		return image, ok
	}
	image := Image{
		SourceID: source.ID, Family: source.Family, Series: source.Series, Architecture: "amd64",
		Filename: filename, URL: source.Base + filename, LTS: source.LTS,
		StandardUntil: source.StandardUntil, SupportPage: source.SupportPage, Signer: signingKey(source),
	}
	if source.Family == "ubuntu" {
		match := ubuntuName.FindStringSubmatch(filename)
		if len(match) == 0 || !matchesSeries(source.Series, match[1]) {
			return Image{}, false
		}
		image.Version, image.Unattended = match[1], "autoinstall"
		if match[2] == "desktop" {
			image.Product, image.Resources = "Ubuntu Desktop", Resources{2, 4096, 32}
			if source.Series == "22.04" {
				image.Unattended = ""
			}
		} else {
			image.Product, image.Resources = "Ubuntu Server", Resources{2, 2048, 24}
		}
	} else {
		match := debianName.FindStringSubmatch(filename)
		if len(match) == 0 || !matchesSeries(source.Series, match[1]) {
			return Image{}, false
		}
		image.Product, image.Version, image.Unattended = "Debian", match[1], "preseed"
		image.Resources = Resources{2, 2048, 20}
	}
	return image, true
}

func matchesSeries(series, version string) bool {
	return version == series || strings.HasPrefix(version, series+".")
}

func compareVersion(a, b string) int {
	first, second := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(first), len(second)); i++ {
		var left, right int
		if i < len(first) {
			left, _ = strconv.Atoi(first[i])
		}
		if i < len(second) {
			right, _ = strconv.Atoi(second[i])
		}
		if left != right {
			return left - right
		}
	}
	return 0
}

func catalogDateReached(until string, now time.Time) bool {
	return until != "" && now.UTC().Format(time.DateOnly) >= until
}

func verifyManifest(ctx context.Context, verifier string, source definition, manifest, signature []byte) error {
	if len(signature) == 0 {
		return errors.New("catalog manifest is missing its detached signature")
	}
	_, err := verifySignedManifest(ctx, verifier, source.Family, signingKey(source), manifest, signature)
	return err
}

func verifySignedManifest(ctx context.Context, verifier, family, fingerprint string, manifest, signature []byte) ([]byte, error) {
	keyring, err := assets.ReadFile("trust/" + family + ".gpg")
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "bbhyper-catalog-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	files := map[string][]byte{"trusted.gpg": keyring, "SHA256SUMS": manifest}
	args := []string{"--status-fd", "2", "--homedir", ".", "--keyring", "./trusted.gpg"}
	if len(signature) != 0 {
		files["SHA256SUMS.sig"] = signature
		args = append(args, "SHA256SUMS.sig", "SHA256SUMS")
	} else {
		args = append(args, "--output", "-", "SHA256SUMS")
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0600); err != nil {
			return nil, err
		}
	}
	cmd := exec.CommandContext(ctx, verifier, args...)
	cmd.Dir = dir
	var status bytes.Buffer
	cmd.Stderr = &status
	content, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("publisher signature verification failed: %w", err)
	}
	scanner := bufio.NewScanner(&status)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) >= 3 && fields[0] == "[GNUPG:]" && fields[1] == "VALIDSIG" && strings.EqualFold(fields[2], fingerprint) {
			if len(signature) != 0 {
				return manifest, nil
			}
			return content, nil
		}
	}
	return nil, errors.New("catalog signature did not match the pinned publisher fingerprint")
}

func metadata(ctx context.Context, client *http.Client, address string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("catalog metadata returned HTTP %d", response.StatusCode)
	}
	const limit = 1024 * 1024
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > limit {
		return nil, errors.New("invalid catalog metadata size")
	}
	return data, nil
}
