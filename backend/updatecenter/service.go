package updatecenter

import (
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"

	"virtualization-platform/update-engine"
)

var (
	ErrUnavailable = errors.New("the update source is not configured")
	ErrBusy        = errors.New("an update check is already running")
)

type Status struct {
	Source            string `json:"source"`
	InstalledVersion  string `json:"installedVersion"`
	Ready             bool   `json:"ready"`
	DistributionReady bool   `json:"distributionReady"`
	Issue             string `json:"issue,omitempty"`
}

type releaseClient interface {
	Check(context.Context, update.Policy, []ed25519.PublicKey) (*update.GitHubUpdate, error)
	Fetch(context.Context, string, update.Policy, []ed25519.PublicKey, string) (*update.StagedUpdate, error)
}

const defaultManagementOrigin = "https://update.boltbytes.com"

func managementOrigin() string {
	if origin := strings.TrimSpace(os.Getenv("BBHYPER_UPDATE_ORIGIN")); origin != "" {
		return origin
	}
	// Preserve explicitly configured direct sources during upgrades.
	if strings.TrimSpace(os.Getenv("BBHYPER_UPDATE_REPOSITORY")) != "" || os.Getenv("BBHYPER_UPDATE_TOKEN_FILE") != "" {
		return ""
	}
	return defaultManagementOrigin
}

type Service struct {
	status       Status
	repository   string
	client       releaseClient
	keys         []ed25519.PublicKey
	cache        string
	verifier     string
	dependencies string
	check        chan struct{}
}

func Load() *Service {
	repository := setting("BBHYPER_UPDATE_REPOSITORY", "skovhuus1/BBhyper")
	s := &Service{
		status:       Status{Source: "BBHyper"},
		repository:   repository,
		cache:        setting("BBHYPER_UPDATE_CACHE", "/var/lib/bbhyper/update-cache"),
		verifier:     setting("BBHYPER_BOOTSTRAP_VERIFIER", "/usr/lib/bbhyper/bbhyper-release"),
		dependencies: setting("BBHYPER_NODE_DEPENDENCIES_DIR", "/var/lib/bbhyper/node-dependencies"),
		check:        make(chan struct{}, 1),
	}
	keys, trustErr := update.LoadPublicKeys(setting("BBHYPER_UPDATE_TRUST_DIR", "/etc/bbhyper/update-keys"))
	if trustErr == nil {
		s.keys = keys
		s.status.DistributionReady = true
	}
	version, err := readSmall(setting("BBHYPER_UPDATE_VERSION_FILE", "/etc/bbhyper/version"))
	installed, ok := strings.CutPrefix(strings.TrimSpace(string(version)), "BBHyper ")
	if err != nil || !ok || !update.ValidVersion(installed) {
		s.status.Issue = "update_version_unavailable"
		return s
	}
	s.status.InstalledVersion = installed
	if trustErr != nil {
		s.status.Issue = "update_trust_unavailable"
		return s
	}
	origin := managementOrigin()
	if origin != "" {
		client, err := update.NewManagementFeed(origin)
		if err != nil {
			s.status.Issue = "update_source_invalid"
			return s
		}
		s.client = client
		s.status.Ready = true
		return s
	}
	token := ""
	if path := os.Getenv("BBHYPER_UPDATE_TOKEN_FILE"); path != "" {
		data, err := readSmall(path)
		token = strings.TrimSpace(string(data))
		clear(data)
		if err != nil || token == "" {
			s.status.Issue = "update_credentials_unavailable"
			return s
		}
	}
	client, err := update.NewGitHub(repository, token)
	if err != nil {
		s.status.Issue = "update_source_invalid"
		return s
	}
	s.client = client
	s.status.Ready = true
	return s
}

// DistributionHandler is used only by the dedicated, isolated service.
func DistributionHandler() (http.Handler, error) {
	repo := setting("BBHYPER_UPDATE_REPOSITORY", "skovhuus1/BBhyper")
	token, err := readSmall(os.Getenv("BBHYPER_UPDATE_TOKEN_FILE"))
	if err != nil || len(strings.TrimSpace(string(token))) == 0 {
		return nil, ErrUnavailable
	}
	defer clear(token)
	client, err := update.NewGitHub(repo, strings.TrimSpace(string(token)))
	if err != nil {
		return nil, err
	}
	keys, err := update.LoadPublicKeys(setting("BBHYPER_UPDATE_TRUST_DIR", "/etc/bbhyper/update-keys"))
	if err != nil || len(keys) == 0 {
		return nil, ErrUnavailable
	}
	return update.DistributionAPI(client, keys, func(notes string) string { return publicNotes(notes, repo) }), nil
}

func (s *Service) Status() Status {
	if s == nil {
		return Status{Issue: "updates_unavailable"}
	}
	return s.status
}

func (s *Service) Check(ctx context.Context, channel string) (*update.GitHubUpdate, error) {
	if !s.Status().Ready {
		return nil, ErrUnavailable
	}
	select {
	case s.check <- struct{}{}:
		defer func() { <-s.check }()
	default:
		return nil, ErrBusy
	}
	release, err := s.client.Check(ctx, update.Policy{InstalledVersion: s.status.InstalledVersion, Channel: channel}, s.keys)
	if release != nil {
		release.Notes = publicNotes(release.Notes, s.repository)
	}
	return release, err
}

func (s *Service) Download(ctx context.Context, channel, manifestID string) (*update.StagedUpdate, error) {
	if !s.Status().Ready {
		return nil, ErrUnavailable
	}
	return s.client.Fetch(ctx, s.cache, update.Policy{InstalledVersion: s.status.InstalledVersion, Channel: channel}, s.keys, manifestID)
}

func (s *Service) OpenDelivery(ctx context.Context, channel, manifestID string) (*update.Delivery, error) {
	if !s.Status().DistributionReady {
		return nil, ErrUnavailable
	}
	return update.OpenCachedDelivery(ctx, s.cache, manifestID, channel, s.keys)
}

func (s *Service) OpenBootstrap(ctx context.Context, channel, manifestID string) (*update.Delivery, string, []ed25519.PublicKey, error) {
	delivery, err := s.OpenDelivery(ctx, channel, manifestID)
	if err != nil {
		return nil, "", nil, err
	}
	return delivery, s.verifier, s.keys, nil
}

func (s *Service) BootstrapTrust() (string, []ed25519.PublicKey, error) {
	if !s.Status().DistributionReady {
		return "", nil, ErrUnavailable
	}
	return s.verifier, s.keys, nil
}

func (s *Service) OpenDependencies(manifest string) (*update.DependencyDelivery, error) {
	if !s.Status().DistributionReady {
		return nil, ErrUnavailable
	}
	return update.OpenDependencyDelivery(s.dependencies, manifest, s.keys)
}

func setting(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func readSmall(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	const limit = 16 * 1024
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err == nil && (len(data) == 0 || len(data) > limit) {
		err = errors.New("invalid update configuration file size")
	}
	return data, err
}

// Release notes may include automatically generated repository links. Keep
// transport details out of customer responses without editing signed data.
func publicNotes(notes, repository string) string {
	lines := strings.Split(notes, "\n")
	kept := lines[:0]
	for _, line := range lines {
		lower := strings.ToLower(line)
		if strings.Contains(lower, "github.com") || strings.Contains(lower, "githubusercontent.com") ||
			repository != "" && strings.Contains(strings.ReplaceAll(lower, "%2f", "/"), strings.ToLower(repository)) {
			continue
		}
		kept = append(kept, line)
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}
